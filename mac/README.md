# Mac app

A menu bar app that lets assistants use things on your Mac through your gateway.
It has Notes and an agent browser; Messages is next.

- It connects out to your gateway and never accepts connections.
- It runs in the App Sandbox. It reads only the Notes folder you pick, read-only, and
  doesn't need Full Disk Access.
- You choose what's on and which Notes folders are shared. Locked and recently deleted
  notes are never shared.
- The browser is separate from yours, off until you turn it on, and works out of sight. It comes
  forward when a site needs you, for example to sign in. See [BrowserKit](BrowserKit/README.md).
- **Recent requests** in its window shows what assistants asked for, without contents. The
  gateway's Activity page has the full log.

## Build and pair

Needs macOS 15.1 and Swift 6.1 (Xcode 16.3) or later.

```bash
mac/build.sh
open "mac/build/Assistant Gateway.app"
```

On your gateway's Home page choose **Add a Mac**, then enter the address and code in the app.
Click **Allow Reading Notes**, confirm the folder it opens, tick the Notes folders to share and
turn sharing on. Folders you add later stay private until you tick them.

## Code

`Sources/HelperCore` has the connection (`GatewayClient`, see `docs/mac-protocol.md`) and the
modules that answer tool calls. `Sources/App` is the menu bar app. To add a feature, write a
`HelperModule`, add it to `AppModel.modules` with a switch, and define its tools in the
gateway's `internal/tools`. Notes are read with [TopoText](https://github.com/mattt/TopoText).

`swift test` in this folder runs the tests. To include the one that talks to a real gateway:

```bash
go build -o /tmp/gateway . && cd mac && GATEWAY_BIN=/tmp/gateway swift test
```
