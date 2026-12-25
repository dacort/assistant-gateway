// Dev app for BrowserKit. Modes:
//   check PORT   pages, liveness, input, blocking and handoff against browserkit-fixtures; saves data for `kept`
//   kept PORT    a second launch: is the saved data still there? Then clears it.
//   paste PORT   Cmd+V through the Edit menu, in the front window
//   idle PORT    memory and CPU of a heavy page's process before it is unloaded, after, and loaded again
//   repl         reads "tool {json}" lines, prints results and events
import AppKit
import BrowserKit
import WebKit

let args = CommandLine.arguments
let port = args.count > 2 ? args[2] : "0"
var failures = 0

func say(_ s: String) { print(s); fflush(stdout) }
@MainActor func report(_ name: String, _ ok: Bool, _ detail: Any = "") { if !ok { failures += 1 }; say("\(ok ? "ok  " : "FAIL") \(name)  \(detail)") }
func locked() -> Bool { (CGSessionCopyCurrentDictionary() as? [String: Any])?["CGSSessionScreenIsLocked"] as? Bool ?? false }
func front() -> String { NSWorkspace.shared.frontmostApplication?.bundleIdentifier ?? "none" }

@MainActor func pageSays(_ b: AgentBrowser, _ js: String) async -> Any? {
    await withCheckedContinuation { c in
        guard let w = b.activeWebView else { return c.resume(returning: nil) }
        w.callAsyncJavaScript("return JSON.stringify(\(js))", arguments: [:], in: nil, in: .page) { r in c.resume(returning: (try? r.get()) as? String) }
    }
}
@MainActor func call(_ b: AgentBrowser, _ tool: String, _ a: [String: Any] = [:]) async -> [String: Any] {
    do { return try JSONSerialization.jsonObject(with: await b.call(tool, args: JSONSerialization.data(withJSONObject: a))) as? [String: Any] ?? [:] }
    catch let e as BrowserToolError { return ["error": e.code, "message": e.message] } catch { return ["error": "\(error)"] }
}
@MainActor func ref(_ b: AgentBrowser, _ label: String) async -> String {
    let t = await call(b, "browser_snapshot")["text"] as? String ?? ""
    return t.split(separator: "\n").joined(separator: " ").components(separatedBy: "\"\(label)\"").first?.components(separatedBy: "[").last?.components(separatedBy: "]").first ?? ""
}

@MainActor func check(_ b: AgentBrowser) async {
    let env = ProcessInfo.processInfo.environment["APP_SANDBOX_CONTAINER_ID"], readable = (try? FileManager.default.contentsOfDirectory(atPath: "/Users/\(NSUserName())")) != nil
    report("running in the sandbox", env != nil && !readable)
    let before = front(), base = "http://localhost:\(port)"
    var r = await call(b, "browser_open", ["url": base + "/input"]); report("page loads", r["title"] as? String == "Input", r)
    r = await call(b, "browser_click", ["ref": await ref(b, "Press me")])
    r = await call(b, "browser_type", ["ref": await ref(b, "Your nickname"), "text": "sandboxed 1"])
    let got = await pageSays(b, "[out.textContent, document.getElementById('name').value, seen.filter(e=>!e.trusted).length]") as? String
    report("trusted click and typing while parked", got == "[\"clicked 1\",\"sandboxed 1\",0]", got ?? "")
    r = await call(b, "browser_open", ["url": base + "/dialogs"])
    r = await call(b, "browser_click", ["ref": await ref(b, "Locate")])
    let loc = await pageSays(b, "out.textContent") as? String; report("location refused", loc == "\"location refused\"", loc ?? "")
    r = await call(b, "browser_open", ["url": "http://127.0.0.1:1/"]); report("local address blocked", r["error"] as? String == "blocked_site")
    r = await call(b, "browser_open", ["url": base + "/live"])
    try? await Task.sleep(for: .seconds(20))
    report("parked page stays live for 20 s", ((await pageSays(b, "stats().fps>25&&stats().tps>=9&&stats().vis=='visible'")) as? String) == "true", await pageSays(b, "stats()") ?? "")
    report("front app unchanged", front() == before && !NSApp.isActive, "\(before), screen locked: \(locked())")
    r = await call(b, "browser_open", ["url": base + "/storage"])
    r = await call(b, "browser_click", ["ref": await ref(b, "Save")])
    // WebKit writes cookies out on its own schedule.
    try? await Task.sleep(for: .seconds(2))
}

@MainActor func kept(_ b: AgentBrowser) async {
    _ = await call(b, "browser_open", ["url": "http://localhost:\(port)/storage"])
    let t = await pageSays(b, "out.textContent") as? String ?? ""
    report("data kept after relaunch", t.contains("cookie:yes storage:kept"), t)
    await b.clearData()
    _ = await call(b, "browser_open", ["url": "http://localhost:\(port)/storage"])
    let c = await pageSays(b, "out.textContent") as? String ?? ""
    report("clearData removes it", c.contains("cookie:no storage:none"), c)
}

/// Physical footprint in MB and CPU seconds so far, or nil once the process is gone.
func usage(_ pid: pid_t) -> (mb: Double, cpu: Double)? {
    var info = rusage_info_v4(), base = mach_timebase_info_data_t()
    let r = withUnsafeMutablePointer(to: &info) { p in p.withMemoryRebound(to: rusage_info_t?.self, capacity: 1) { proc_pid_rusage(pid, RUSAGE_INFO_V4, $0) } }
    guard r == 0 else { return nil }
    mach_timebase_info(&base)
    return (Double(info.ri_phys_footprint) / 1_048_576, Double(info.ri_user_time + info.ri_system_time) * Double(base.numer) / Double(base.denom) / 1e9)
}

/// Run it unsandboxed (.build/debug/browserkit-harness): the sandbox hides other processes' usage.
@MainActor func idle(_ b: AgentBrowser) async {
    // Private, so only here: which process draws the page.
    func pid() -> pid_t { b.activeWebView?.value(forKey: "_webProcessIdentifier") as? pid_t ?? 0 }
    func measure(_ when: String, _ page: pid_t) async {
        let all = [("page", page), ("app", getpid())], before = all.map { usage($0.1) }
        try? await Task.sleep(for: .seconds(10))
        for ((name, p), a) in zip(all, before) {
            guard let a, let z = usage(p) else { say("\(when), \(name): process \(p) is gone"); continue }
            say("\(when), \(name): process \(p), \(Int(z.mb)) MB, \(String(format: "%.1f", (z.cpu - a.cpu) * 10))% CPU over 10 s")
        }
    }
    _ = await call(b, "browser_open", ["url": "http://localhost:\(port)/heavy"])
    try? await Task.sleep(for: .seconds(5))
    let first = pid()
    await measure("before", first)
    b.idleLimit = .seconds(1)
    let start = ContinuousClock.now
    while usage(first) != nil, start.duration(to: .now) < .seconds(60) { try? await Task.sleep(for: .milliseconds(50)) }
    report("the page's process exits", usage(first) == nil, "\(start.duration(to: .now)) after the limit was set to 1 s")
    b.idleLimit = .seconds(1800)
    await measure("asleep", first)
    let r = await call(b, "browser_snapshot")
    report("loads again", r["title"] as? String == "Heavy", r["notice"] ?? "")
    try? await Task.sleep(for: .seconds(5))
    await measure("awake again", pid())
}

@MainActor func paste(_ b: AgentBrowser) async {
    _ = await call(b, "browser_open", ["url": "http://localhost:\(port)/input"])
    _ = await call(b, "browser_click", ["ref": await ref(b, "Your nickname")])
    let board = NSPasteboard.general
    let saved = (board.pasteboardItems ?? []).map { old in
        let i = NSPasteboardItem()
        for t in old.types { if let d = old.data(forType: t) { i.setData(d, forType: t) } }
        return i
    }
    b.showWindow()
    try? await Task.sleep(for: .seconds(0.8))
    let active = NSApp.isActive, key = NSApp.keyWindow != nil
    board.clearContents()
    board.setString("dummy-paste", forType: .string)
    for (c, code) in [("a", UInt16(0)), ("v", 9)] {
        for t in [NSEvent.EventType.keyDown, .keyUp] {
            if let e = NSEvent.keyEvent(with: t, location: .zero, modifierFlags: .command, timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: NSApp.keyWindow?.windowNumber ?? 0,
                                        context: nil, characters: c, charactersIgnoringModifiers: c, isARepeat: false, keyCode: code) { NSApp.sendEvent(e) }
        }
        try? await Task.sleep(for: .seconds(0.3))
    }
    // Behind a locked screen no window can take the keyboard. The paste action itself can still be checked.
    var viaAction: String?
    if !key, let w = b.activeWebView {
        w.selectAll(nil)
        NSApp.sendAction(#selector(NSText.paste(_:)), to: w, from: nil)
        try? await Task.sleep(for: .seconds(0.3))
        viaAction = await pageSays(b, "document.getElementById('name').value") as? String
    }
    board.clearContents()
    if !saved.isEmpty { board.writeObjects(saved) }
    let v = await pageSays(b, "document.getElementById('name').value") as? String
    if let viaAction {
        report("the Edit menu's paste action works on the web view", viaAction == "\"dummy-paste\"", viaAction)
        return say("SKIP Cmd+V itself: the window could not take the keyboard (screen locked: \(locked())). Clipboard items restored: \(saved.count)")
    }
    report("Cmd+V pastes through the Edit menu", v == "\"dummy-paste\"", "value \(v ?? "nil"), app active: \(active), key window: \(key), clipboard items restored: \(saved.count)")
}

@MainActor func repl(_ b: AgentBrowser) async {
    b.onEvent = { e in say("event " + String(decoding: (try? JSONEncoder().encode(e)) ?? Data(), as: UTF8.self)) }
    say("ready")
    while let line = await Task.detached(operation: { readLine() }).value {
        let p = line.split(separator: " ", maxSplits: 1).map(String.init)
        guard let tool = p.first else { continue }
        do {
            let d = try await b.call(tool, args: Data((p.count > 1 ? p[1] : "{}").utf8))
            let o = try JSONSerialization.jsonObject(with: d) as? [String: Any] ?? [:]
            for (k, v) in o.sorted(by: { $0.key < $1.key }) where k != "text" { say("\(k): \(v)") }
            if let t = o["text"] { say("text:\n\(t)") }
        } catch { say("error \(error)") }
        say("--")
    }
}

@MainActor func editMenu() -> NSMenu {
    let edit = NSMenu(title: "Edit")
    for (t, a, k) in [("Undo", "undo:", "z"), ("Cut", "cut:", "x"), ("Copy", "copy:", "c"), ("Paste", "paste:", "v"), ("Select All", "selectAll:", "a")] { edit.addItem(withTitle: t, action: Selector(a), keyEquivalent: k) }
    let main = NSMenu(), app = NSMenuItem(), item = NSMenuItem()
    app.submenu = NSMenu()
    item.submenu = edit
    main.addItem(app); main.addItem(item)
    return main
}

let app = NSApplication.shared
app.setActivationPolicy(.accessory)
app.mainMenu = editMenu()
Task { @MainActor in
    let store = UUID(uuidString: "1F6C3B52-2B0C-4C53-9D5E-0B1E6C1B7A21")!
    let b = AgentBrowser(storeID: store, sites: .init(), localExceptions: ["localhost:\(port)"])
    switch args.dropFirst().first {
    case "check": await check(b)
    case "kept": await kept(b)
    case "paste": await paste(b)
    case "idle": await idle(b)
    case "repl": await repl(b)
    default: say("modes: check PORT, kept PORT, paste PORT, idle PORT, repl")
    }
    b.stop()
    exit(failures == 0 ? 0 : 1)
}
app.run()
