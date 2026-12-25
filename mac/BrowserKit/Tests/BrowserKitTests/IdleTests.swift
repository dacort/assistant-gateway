import AppKit
import WebKit
import XCTest
@testable import BrowserKit

final class IdleTests: BrowserTestCase {
    private var visits: [BrowserEvent] { events.filter { $0.kind == .visit } }
    private func requests(_ line: String) -> Int { server.requests.count { $0 == line } }
    private func states(as client: String = "") async throws -> [String?] {
        (try await run("browser_tabs", as: client)["items"] as? [[String: Any]] ?? []).map { $0["state"] as? String }
    }
    /// Lets every tab go to sleep, then puts the real limit back.
    private func sleepAll(line: UInt = #line) async {
        browser.idleLimit = .milliseconds(200)
        let ok = await until(5) { self.browser.tabs.allSatisfy(\.asleep) }; XCTAssertTrue(ok, line: line)
        browser.idleLimit = .seconds(1800)
    }
    /// The page's process, by a private property that only tests and the harness use.
    private func process(_ t: Tab) -> pid_t { t.web.value(forKey: "_webProcessIdentifier") as? pid_t ?? 0 }

    func testIdlePageIsLetGo() async throws {
        try await open("/input")
        let tab = browser.tabs[0], pid = process(tab)
        XCTAssertGreaterThan(pid, 0); XCTAssertEqual(kill(pid, 0), 0)
        weak var web = tab.web; weak var window = browser.window
        XCTAssertNotNil(browser.idleCheck)
        await sleepAll()
        let gone = await until(5) { web == nil }; XCTAssertTrue(gone, "the web view is still held")
        let exited = await until(10) { kill(pid, 0) != 0 }; XCTAssertTrue(exited, "the page's process is still running")
        XCTAssertNil(browser.window); let closed = await until(5) { window == nil }; XCTAssertTrue(closed, "nothing is parked")
        XCTAssertNil(browser.idleCheck, "no check runs with every tab asleep")
    }
    func testSleepingTabKeepsItsPlace() async throws {
        try await open("/links"); try await click("New tab link"); try await open("/input?q=mine#part", as: "b")
        let before = browser.tabs.map { [$0.id, $0.client, $0.opener ?? "-", $0.committed!.absoluteString, $0.shownTitle] }
        await sleepAll()
        XCTAssertEqual(browser.tabs.map { [$0.id, $0.client, $0.opener ?? "-", $0.committed!.absoluteString, $0.shownTitle] }, before)
        let r = try await run("browser_tabs"), items = r["items"] as! [[String: Any]]
        XCTAssertEqual(items.map { $0["tab"] as? String }, ["t1", "t2"]); XCTAssertEqual(items.map { $0["state"] as? String }, ["asleep", "asleep"])
        XCTAssertEqual(items.map { $0["title"] as? String }, ["Links", "Plain"]); XCTAssertEqual(items.map { $0["active"] as? Bool }, [false, true])
        let page = try await run("browser_status")["page"] as? [String: Any]; XCTAssertEqual(page?["state"] as? String, "asleep"); XCTAssertEqual(page?["url"] as? String, base + "/plain")
        XCTAssertTrue(browser.tabs.allSatisfy(\.asleep), "looking at the list wakes nothing")
        for _ in 0..<8 { try await open("/plain") }
        await fails("bad_args") { try await self.open("/plain") }
        try await run("browser_tabs", ["close": "t1"]); try await open("/plain")
    }
    func testEachTabIsJudgedAlone() async throws {
        try await open("/input"); try await open("/input")
        browser.idleLimit = .seconds(1.5)
        for _ in 0..<5 { await pause(0.3); try await run("browser_scroll", ["direction": "down", "tab": "t2"]) }
        let ok = await until(1) { self.browser.tabs[0].asleep }; XCTAssertTrue(ok); XCTAssertFalse(browser.tabs[1].asleep)
        let s = try await states(); XCTAssertEqual(s, ["asleep", nil])
    }
    func testPageCantKeepItselfAwake() async throws {
        try await open("/plain")
        browser.idleLimit = .seconds(1)
        _ = await pageSays("(setInterval(()=>history.pushState({},'','/own'+Math.random()),100), setTimeout(()=>location='/input',500), 0)")
        let ok = await until(3) { self.browser.tabs[0].asleep }; XCTAssertTrue(ok)
    }
    func testNotDuringACallOrHandoff() async throws {
        try await open("/plain", as: "b"); try await open("/plain")
        browser.idleLimit = .milliseconds(300)
        let b = browser!, slow = try JSONSerialization.data(withJSONObject: ["url": base + "/slow", "tab": "t2"])
        let call = Task { try await b.call("browser_open", args: slow) }
        await pause(1.5)
        XCTAssertFalse(b.tabs.contains(where: \.asleep))
        _ = try await call.value
        b.showWindow()
        await pause(1.2)
        XCTAssertFalse(b.tabs.contains(where: \.asleep))
        giveBack()
        XCTAssertFalse(b.tabs[1].asleep, "just shown to the person")
        let ok = await until(3) { b.tabs.allSatisfy(\.asleep) }; XCTAssertTrue(ok)
    }
    func testSnapshotWakes() async throws {
        try await open("/input"); try await type("Your nickname", "typed before")
        let old = try ref("Press me", in: try await text())
        await sleepAll()
        await fails("stale_ref") { try await self.run("browser_click", ["ref": old]) }
        await fails("stale_ref") { try await self.run("browser_type", ["ref": old, "text": "x"]) }
        await fails("not_found") { try await self.run("browser_snapshot", ["offset": 10]) }
        for (tool, args) in [("browser_press", ["key": "Tab"]), ("browser_scroll", ["direction": "down"]), ("browser_back", [:]), ("browser_back", ["tab": "t1"])] {
            do { let r = try await run(tool, args); XCTFail("\(r)") } catch let e as BrowserToolError { XCTAssertEqual(e.code, "stale_ref"); XCTAssertTrue(e.message.contains("browser_snapshot"), e.message) }
        }
        XCTAssertTrue(browser.tabs[0].asleep); XCTAssertNil(browser.window); XCTAssertEqual(requests("GET /input"), 1)
        let r = try await run("browser_snapshot"), t = r["text"] as! String
        XCTAssertEqual(r["tab"] as? String, "t1"); XCTAssertEqual(r["state"] as? String, "ready"); XCTAssertEqual(r["title"] as? String, "Input")
        XCTAssertTrue((r["notice"] as? String)?.contains("unloaded while idle") == true, "\(r)")
        XCTAssertFalse(t.contains("typed before"), t); XCTAssertEqual(requests("GET /input"), 2)
        // It works like any page, and says so only once.
        try await run("browser_click", ["ref": try ref("Press me", in: t)]); let s = await says("out.textContent"); XCTAssertEqual(s, "clicked 1")
        let again = try await run("browser_snapshot"); XCTAssertNil(again["notice"])
        await fails("not_found") { try await self.run("browser_back") }
    }
    func testAPostIsNotRepeated() async throws {
        try await open("/post-form")
        let r = try await type("Word", "hello", ["submit": true]); XCTAssertEqual(r["title"] as? String, "Posted")
        await sleepAll()
        let again = try await run("browser_snapshot"); XCTAssertEqual(again["title"] as? String, "Posted")
        XCTAssertEqual(requests("POST /posted"), 1); XCTAssertEqual(requests("GET /posted"), 1)
    }
    func testOpenSkipsTheOldPage() async throws {
        try await open("/input"); try await open("/links")
        browser.idleLimit = .seconds(1)
        for _ in 0..<5 { await pause(0.3); try await run("browser_scroll", ["direction": "down", "tab": "t2"]) }
        browser.idleLimit = .seconds(1800)
        XCTAssertTrue(browser.tabs[0].asleep); XCTAssertNotNil(browser.window)
        let r = try await run("browser_open", ["url": base + "/plain", "tab": "t1"])
        XCTAssertEqual(r["title"] as? String, "Plain"); XCTAssertEqual(r["tab"] as? String, "t1"); XCTAssertNil(r["notice"])
        XCTAssertEqual(requests("GET /input"), 1); XCTAssertEqual(browser.tabs.map(\.id), ["t1", "t2"])
        XCTAssertTrue(browser.window!.holds(browser.tabs[0].web), "drawn in the window like any tab in use")
        // A new address that doesn't work leaves the old one to come back to.
        await sleepAll()
        await fails("blocked_site") { try await self.run("browser_open", ["url": self.base + "/redirect-out", "tab": "t1"]) }
        XCTAssertTrue(browser.tabs[0].asleep); XCTAssertNil(browser.window)
        let back = try await run("browser_snapshot", ["tab": "t1"]); XCTAssertEqual(back["url"] as? String, base + "/plain")
    }
    func testFailedWakeKeepsTheAddress() async throws {
        try await open("/named"); let port = server.port
        await sleepAll()
        server.stop(); await pause(0.2)
        await fails("load_failed") { try await self.run("browser_snapshot") }
        XCTAssertTrue(browser.tabs[0].asleep); XCTAssertEqual(browser.tabs[0].committed?.absoluteString, "http://localhost:\(port)/named")
        browser.showWindow()
        let told = await until { self.windowText().contains("couldn't be loaded again") }; XCTAssertTrue(told, windowText())
        giveBack()
    }
    private func windowText() -> String {
        func all(_ v: NSView) -> [String] { ((v as? NSTextField).map { [$0.stringValue] } ?? []) + v.subviews.flatMap(all) }
        return browser.window?.contentView.map(all)?.joined(separator: "|") ?? ""
    }

    func testHandoffWakesFirst() async throws {
        try await open("/input"); await sleepAll()
        let r = try await run("browser_handoff", ["reason": "Look at this"])
        XCTAssertEqual(r["state"] as? String, "handoff"); XCTAssertEqual(browser.handoff?.reason, "The assistant asks: Look at this")
        XCTAssertFalse(browser.window!.parked); XCTAssertTrue(browser.window!.holds(browser.tabs[0].web))
        let s = await says("document.title"); XCTAssertEqual(s, "Input")
        giveBack()
        _ = await until { self.visits.count == 2 }
        XCTAssertEqual(visits.map { $0.detail["driver"] }, ["agent", "agent"]); XCTAssertEqual(visits.last?.client, "")
    }
    func testThePersonWakesWhatTheySee() async throws {
        try await open("/input", as: "a"); try await open("/plain", as: "b"); await sleepAll()
        browser.showWindow()
        XCTAssertEqual(browser.window!.pickable, ["t1", "t2"])
        var ok = await until { self.browser.tabs[1].web?.title == "Plain" }; XCTAssertTrue(ok)
        XCTAssertTrue(browser.tabs[0].asleep, "only the one in front")
        browser.window!.onPickTab?("t1")
        ok = await until { self.browser.tabs[0].web?.title == "Input" }; XCTAssertTrue(ok); XCTAssertTrue(browser.window!.holds(browser.tabs[0].web))
        ok = await until { self.visits.count == 4 }; XCTAssertTrue(ok, "\(visits)")
        for v in visits.suffix(2) { XCTAssertEqual(v.detail["driver"], "human"); XCTAssertNil(v.client); XCTAssertNil(v.detail["title"]) }
        giveBack()
    }
    func testVisitsAroundSleep() async throws {
        try await open("/spa")
        browser.idleLimit = .milliseconds(200)
        // Changed just before it falls asleep, so the visit is still waiting for its title.
        _ = await pageSays("(history.pushState({},'','/plain'), 0)")
        let ok = await until { self.browser.tabs[0].asleep }; XCTAssertTrue(ok)
        browser.idleLimit = .seconds(1800)
        XCTAssertEqual(visits.map { $0.detail["url"] }, [base + "/spa", base + "/plain"])
        await pause(0.8); XCTAssertEqual(events.count, 2, "sleeping is not an event")
        try await text()
        let logged = await until { self.visits.count == 3 }; XCTAssertTrue(logged)
        XCTAssertEqual(visits.last?.detail, ["url": base + "/plain", "driver": "agent", "title": "Plain"]); XCTAssertEqual(visits.last?.client, "")
    }
    func testWhatThePersonDidStaysPrivateAfterWaking() async throws {
        try await open("/plain"); browser.showWindow()
        _ = await pageSays("(location='/input?typed=PERSONAL', 0)")
        let ok = await until { self.browser.shown?.web.title == "Input" }; XCTAssertTrue(ok)
        giveBack(); await sleepAll()
        let tabs = try await run("browser_tabs"); XCTAssertFalse("\(tabs)".contains("PERSONAL"), "\(tabs)")
        let r = try await run("browser_snapshot")
        XCTAssertFalse("\(r)".contains("PERSONAL"), "\(r)"); XCTAssertEqual(r["url"] as? String, base + "/input")
        XCTAssertTrue((r["text"] as! String).contains("\"Your nickname\" (filled in)"), "\(r)")
        let logged = await until { self.visits.count == 3 }; XCTAssertTrue(logged)
        XCTAssertEqual(visits.last?.detail, ["url": base + "/input", "driver": "agent"], "the assistant loaded it, but the title may repeat what the person typed")
        try await type("Your nickname", "mine"); let t = try await text(); XCTAssertTrue(t.contains("\"Your nickname\" = \"mine\""), t)
    }
    func testSignInPageAsksAgainUnlessGivenBack() async throws {
        // Moved there by itself, too late to raise the window.
        browser.grace = .zero
        try await open("/later"); let moved = await until(5) { self.browser.shown?.web.title == "Sign in" }; XCTAssertTrue(moved)
        await sleepAll()
        await fails("handoff_required") { try await self.run("browser_snapshot") }
        XCTAssertFalse(browser.window!.parked)
        giveBack(); await sleepAll()
        let t = try await text(); XCTAssertTrue(t.contains("Password"), t); XCTAssertNil(browser.handoff)
        await fails("handoff_required") { try await self.click("Sign in") }
    }
    func testOrdersAreNotPlacedByWaking() async throws {
        try await open("/plain"); browser.showWindow()
        _ = await pageSays("(location='/place-order', 0)")
        let ok = await until { self.browser.shown?.web.title == "BOUGHT" }; XCTAssertTrue(ok)
        giveBack(); await sleepAll()
        await fails("blocked_site") { try await self.run("browser_snapshot") }
        await fails("blocked_site") { try await self.run("browser_handoff", ["reason": "x"]) }
        browser.showWindow()
        let told = await until { self.windowText().contains("place an order") }; XCTAssertTrue(told, windowText())
        giveBack()
        XCTAssertEqual(requests("GET /place-order"), 1); XCTAssertTrue(browser.tabs[0].asleep)
    }
    func testOffSwitchClearingAndSiteLists() async throws {
        try await open("/plain"); try await run("browser_open", ["url": "http://127.0.0.1:\(server.port)/plain"]); await sleepAll()
        try await browser.setSites(.init(blocked: ["127.0.0.1"]))
        XCTAssertEqual(browser.tabs.map(\.id), ["t1"]); XCTAssertTrue(browser.tabs[0].asleep)
        let r = try await run("browser_snapshot"); XCTAssertEqual(r["tab"] as? String, "t1")
        await sleepAll(); await browser.clearData(); XCTAssertTrue(browser.tabs.isEmpty)
        try await open("/plain"); await sleepAll(); browser.stop(); XCTAssertTrue(browser.tabs.isEmpty); XCTAssertNil(browser.idleCheck)
        browser.start(); await fails("not_found") { try await self.run("browser_snapshot") }
    }
    func testSignInsSurviveSleep() async throws {
        try await open("/storage"); try await click("Save"); await sleepAll()
        let t = try await text(); XCTAssertTrue(t.contains("cookie:yes storage:kept"), t)
    }
}
