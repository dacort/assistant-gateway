import AppKit
import WebKit

enum PressKey: String, CaseIterable {
    case enter = "Enter", escape = "Escape", tab = "Tab", up = "ArrowUp", down = "ArrowDown", left = "ArrowLeft", right = "ArrowRight"
    case pageUp = "PageUp", pageDown = "PageDown", backspace = "Backspace", space = "Space"

    init?(name: String) {
        let n = name.lowercased(), alias = ["return": "enter", "esc": "escape", "up": "arrowup", "down": "arrowdown", "left": "arrowleft", "right": "arrowright", " ": "space"]
        guard let k = Self.allCases.first(where: { $0.rawValue.lowercased() == alias[n] ?? n }) else { return nil }
        self = k
    }
    var stroke: (chars: String, code: UInt16, flags: NSEvent.ModifierFlags) {
        func fn(_ c: Int) -> String { String(UnicodeScalar(UInt16(c))!) }
        switch self {
        case .enter: return ("\r", 36, [])
        case .escape: return ("\u{1b}", 53, [])
        case .tab: return ("\t", 48, [])
        case .backspace: return ("\u{7f}", 51, [])
        case .space: return (" ", 49, [])
        case .up: return (fn(NSUpArrowFunctionKey), 126, [.function, .numericPad])
        case .down: return (fn(NSDownArrowFunctionKey), 125, [.function, .numericPad])
        case .left: return (fn(NSLeftArrowFunctionKey), 123, [.function, .numericPad])
        case .right: return (fn(NSRightArrowFunctionKey), 124, [.function, .numericPad])
        case .pageUp: return (fn(NSPageUpFunctionKey), 116, .function)
        case .pageDown: return (fn(NSPageDownFunctionKey), 121, .function)
        }
    }
}

/// Sends real AppKit events straight to the web view. They reach the page as trusted input without the
/// window being key, and never pass through the system, so they can't land in another app.
@MainActor
final class Input {
    private unowned let web: WKWebView
    private var mouse = NSPoint(x: 5, y: 5)
    init(_ web: WKWebView) { self.web = web }

    private static let codes: [Character: UInt16] = ["a":0,"s":1,"d":2,"f":3,"h":4,"g":5,"z":6,"x":7,"c":8,"v":9,"b":11,"q":12,"w":13,"e":14,"r":15,"y":16,"t":17,"1":18,"2":19,"3":20,"4":21,"6":22,"5":23,"9":25,"7":26,"8":28,"0":29,"o":31,"u":32,"i":34,"p":35,"l":37,"j":38,"k":40,"n":45,"m":46," ":49,"-":27,".":47,",":43,"/":44]

    /// Page coordinates to window coordinates. The web view is flipped, so convert(_:to:) does the y flip.
    private func windowPoint(_ p: NSPoint) -> NSPoint { web.convert(NSPoint(x: p.x * web.pageZoom, y: p.y * web.pageZoom), to: nil) }
    func isAt(_ p: NSPoint) -> Bool { let w = windowPoint(p); return abs(w.x - mouse.x) < 1 && abs(w.y - mouse.y) < 1 }

    private func event(_ t: NSEvent.EventType, _ p: NSPoint, clicks: Int = 0) -> NSEvent? {
        NSEvent.mouseEvent(with: t, location: p, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: web.window?.windowNumber ?? 0,
                           context: nil, eventNumber: 0, clickCount: clicks, pressure: t == .leftMouseDown ? 1 : 0)
    }

    func move(to page: NSPoint) async {
        let a = mouse, b = windowPoint(page)
        for i in 1...8 {
            let f = Double(i) / 8, e = f * f * (3 - 2 * f)
            guard let m = event(.mouseMoved, NSPoint(x: a.x + (b.x - a.x) * e, y: a.y + (b.y - a.y) * e)) else { continue }
            // WebKit listens for moves through its tracking area's owner, not the view's responder method.
            let sel = #selector(NSResponder.mouseMoved(with:))
            let owners = web.trackingAreas.filter { $0.options.contains(.mouseMoved) }.compactMap { $0.owner as? NSObject }.filter { $0.responds(to: sel) }
            if owners.isEmpty { web.mouseMoved(with: m) } else { owners.forEach { $0.perform(sel, with: m) } }
            await pause(0.008)
        }
        mouse = b
    }

    /// Never split by cancellation: a press without its release would leave the page mid-drag.
    func click() async {
        if let e = event(.leftMouseDown, mouse, clicks: 1) { web.mouseDown(with: e) }
        await pause(0.04)
        if let e = event(.leftMouseUp, mouse, clicks: 1) { web.mouseUp(with: e) }
    }

    func press(_ k: PressKey) async { let s = k.stroke; await key(s.chars, s.code, s.flags) }

    /// Keystrokes where the character has a key, since many pages listen for them; otherwise direct insertion.
    func type(_ c: Character) async {
        if let code = Self.codes[Character(c.lowercased())] { await key(String(c), code, c.isUppercase ? .shift : []) } else { insert(String(c)) }
    }
    func insert(_ s: String) { (web as NSResponder as? any NSTextInputClient)?.insertText(s, replacementRange: NSRange(location: NSNotFound, length: 0)) }

    private func key(_ chars: String, _ code: UInt16, _ flags: NSEvent.ModifierFlags) async {
        for t in [NSEvent.EventType.keyDown, .keyUp] {
            guard let e = NSEvent.keyEvent(with: t, location: mouse, modifierFlags: flags, timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: web.window?.windowNumber ?? 0,
                                           context: nil, characters: chars, charactersIgnoringModifiers: chars, isARepeat: false, keyCode: code) else { continue }
            if t == .keyDown { web.keyDown(with: e) } else { web.keyUp(with: e) }
            await pause(0.006)
        }
    }

    func wheel(_ dy: Double) {
        // Building a CGEvent needs no permission; only posting it to the system would.
        guard let cg = CGEvent(scrollWheelEvent2Source: nil, units: .pixel, wheelCount: 1, wheel1: Int32(dy), wheel2: 0, wheel3: 0) else { return }
        // An NSEvent made this way has no window, so WebKit reads its screen location as window coordinates.
        // Give it the window point, flipped the way CGEvent expects.
        cg.location = CGPoint(x: mouse.x, y: (NSScreen.screens.first?.frame.maxY ?? 0) - mouse.y)
        if let e = NSEvent(cgEvent: cg) { web.scrollWheel(with: e) }
    }
}

/// A wait that cancellation doesn't shorten.
@MainActor func pause(_ s: Double) async {
    await withCheckedContinuation { c in DispatchQueue.main.asyncAfter(deadline: .now() + s) { c.resume() } }
}
