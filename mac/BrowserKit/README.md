# BrowserKit

A web browser an assistant can use through tool calls, and a person can take over. It is a `WKWebView` in a
window parked off-screen: pages stay live, clicks and typing are real AppKit events, and nothing touches the
person's keyboard, mouse or front app. For sign-in, checkout and payment the window comes forward and the
assistant waits.

Swift package, macOS 15.1 or later, no dependencies.

## Using it

```swift
let browser = AgentBrowser(sites: SiteRules(blocked: ["example.com"]))   // allowOnly: limits pages to a list
browser.onEvent = { event in log(event) }
let result = try await browser.call("browser_open", args: Data(#"{"url":"example.org"}"#.utf8))
```

| | |
|---|---|
| `call(_:args:) async throws -> Data` | One tool, JSON objects in and out. Throws `BrowserToolError(code:message:)` for the assistant to read, `CancellationError` if its task is cancelled. Calls run one at a time and end within 45 seconds. |
| `onEvent` | `BrowserEvent`, encoding to `{"time","kind","detail"}`. Kinds: `browser_visit`, `browser_blocked`, `browser_handoff_start`, `browser_handoff_end`. |
| `showWindow()` | Opens the window for the person. This is a handoff, so the assistant pauses. |
| `stop()` / `start()` | Off switch: ends the running call, closes every page, refuses calls with `off`. |
| `clearData()` | Closes every page and deletes cookies, storage and caches. |
| `setSites(_:)` | Replaces the site lists and closes pages they refuse. |

Data lives in a named `WKWebsiteDataStore`, so sign-ins survive a relaunch. Pass `storeID` to keep several apart.

### What the app must provide

- `com.apple.security.network.client`. Nothing else is needed under App Sandbox.
- `NSAllowsArbitraryLoadsInWebContent` under `NSAppTransportSecurity`, if plain `http` pages should open. `https`
  is tried first either way (macOS 15.2 and later).
- A main menu with a standard **Edit** menu. Without one, Cmd+C and Cmd+V do nothing in the window.
- Its own alert when a handoff starts. The window comes forward without taking the keyboard, because the person
  may be typing somewhere else.

## Tools

Results carry the page: `{"tab","url","title","state"}`, where state is `ready`, `loading` or `handoff`, plus
`notice` when something was refused or needs explaining.

| Tool | Arguments | Adds |
|---|---|---|
| `browser_open` | `url`, `tab`? | New tab unless `tab` is given; 10 tabs at most |
| `browser_snapshot` | `tab`?, `offset`? | `text` (30,000 characters at most), `next_offset`? |
| `browser_click` | `ref` | `opened_tab`?, `dialog`? |
| `browser_type` | `ref`, `text`, `clear`? = true, `submit`? = false | Also chooses from a list, by option text |
| `browser_press` | `key` | |
| `browser_scroll` | `direction` or `ref` | `scroll`: `top`, `height`, `view` |
| `browser_back` | `tab`? | |
| `browser_tabs` | `close`? | `items` |
| `browser_handoff` | `reason` | |
| `browser_status` | | `{"state","reason"?,"waiting_seconds"?,"page"?}` |

Error codes: `handoff_active`, `handoff_required`, `stale_ref`, `not_found`, `covered`, `blocked_site`, `bad_args`,
`load_failed`, `timeout`, `off`.

A ref such as `s4e12` belongs to snapshot 4. It is refused once a newer snapshot of that tab exists, the page has
moved on, or the element's name or target has changed. A click is never retried. The check that the target is
what is at that point runs again inside the page's own `mousedown`, so something sliding in front at the last
moment gets nothing.

## Safety

All of this is enforced in code, not left to tool descriptions.

- **Private fields.** Password, one-time-code, card and similar fields are recognised by type, `autocomplete` and
  name. The page script never returns their contents, and the assistant can't type in them, even if the page moves
  the focus there mid-word.
- **Handoff.** Sign-in, checkout and payment pages bring the window forward, by address or because such a field is
  showing. "Give it back" or closing the window ends it. If the page is still private, the assistant may read it
  and leave, but not act on it.
- **Purchases.** Clicks and Enter that look like they buy, pay, order or subscribe are refused, judged by name,
  identifier, form action and destination. Adding to a cart is allowed.
- **After a handoff**, field values the assistant didn't type itself show only as "filled in". Events for pages the
  person opened are marked `human` and have no title. Event addresses never have a query or fragment.
- **Addresses.** Only `http` and `https`. Local, private and link-local addresses and local names are blocked for
  pages, redirects, frames and what pages load themselves.
- **Refused outright:** downloads, file uploads, camera, microphone, screen capture, location, stored-password (HTTP) sign-in.

### What it can't promise

- **Purchase and sign-in detection is best effort.** A button called "Continue" that places an order from a page with
  an ordinary address will not be caught. The tables are in `SafetyRules.swift`; add cases there and to `RulesTests`.
  Expect some refusals that weren't needed, too.
- **DNS rebinding.** A name is looked up before a page or frame opens and refused if it points into the local
  network, but WebKit looks it up again itself, and a hostile name server can answer differently. What pages load
  themselves is checked by name and literal address only, never by lookup. Content rules may not cover WebRTC or
  service workers; that wasn't tested.
- **Page text is page text.** Snapshots leave out hidden text where that can be told from layout and style, but not
  text covered by something else. Whatever a site shows after the person signs in or fills a form, the assistant
  can read. A page address can also contain what someone typed.
- **Copy buttons** on pages can change the person's clipboard.
- **Staying live off-screen** depends on how WebKit reads window state today (see `BrowserWindow`). It isn't a
  documented contract, so run the harness check after macOS updates.
- **Not supported:** date, time and color pickers, drag and drop, text inside PDFs and canvases, closed shadow roots.
- 1Password's Universal Autofill did not fill in a `WKWebView` test app, so the person pastes or types during a handoff.

### Not verified yet

- **Cmd+V.** The Edit menu's paste action works on the web view in the sandboxed app. The shortcut itself has not
  been confirmed; run `./Harness/check.sh --paste` with the screen unlocked.
- **Leaving the front app alone.** The tests check it, but so far have only run behind a locked screen.
- **Long periods behind a locked screen.** Checked for 20 seconds with this build. An earlier 10-minute run of a
  prototype slowed to 30 frames a second and one-second timers after about five minutes.
- **Other macOS versions.** Only run on macOS 27.2.1.

## Testing

```bash
./run-tests.sh                 # every test in its own process, about 30 seconds; or: swift test
./Harness/make-app.sh          # sandboxed, signed .app; pass a codesign identity to use one
./Harness/check.sh             # that app against local pages: input, liveness, blocking, data across a relaunch
./Harness/check.sh --paste     # Cmd+V. Takes the keyboard for a moment, so run it with the screen unlocked
```

The tests open windows, some of them in front for a moment. For a browser you can drive by hand, run
`.build/Harness.app/Contents/MacOS/browserkit-harness repl` and type `browser_open {"url":"example.org"}`.

Only tests and the harness can lift the local-address block (`localExceptions`, package access), and only for one
exact host and port.
