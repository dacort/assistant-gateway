# Mac app

A menu bar app that lets assistants use things on your Mac through your gateway.
It has Notes, Messages and an agent browser.

- It connects out to your gateway and never accepts connections.
- It runs in the App Sandbox. It reads only the Notes and Messages folders, once you pick
  them, read-only, and doesn't need Full Disk Access.
- You choose what's on and which Notes folders are shared. Locked and recently deleted
  notes are never shared.
- Messages goes back one year and leaves out conversations you never replied to, unless you change
  that. You can keep any conversation private. Texts that look like they hold a sign-in code or a
  password link are held back on the Mac, going by their wording, so an unusual one can slip through.
  Contacts access is optional and only gives conversations names.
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
turn sharing on. Folders you add later stay private until you tick them. Messages works the same way: **Allow
Reading Messages**, then turn it on.

## Code

`Sources/HelperCore` has the connection (`GatewayClient`, see `docs/mac-protocol.md`) and the
modules that answer tool calls. `Sources/App` is the menu bar app. To add a feature, write a
`HelperModule`, add it to `AppModel.modules` with a switch, and define its tools in the
gateway's `internal/tools`. Notes are read with [TopoText](https://github.com/mattt/TopoText).
Messages is read with our own queries.

To see how Messages fares on your own database, in counts and timings but never contents, run
`"mac/build/Assistant Gateway.app/Contents/MacOS/AssistantGateway" --check-messages`. It needs the
folder allowed in the app first.

`swift test` in this folder runs the tests. To include the one that talks to a real gateway:

```bash
go build -o /tmp/gateway . && cd mac && GATEWAY_BIN=/tmp/gateway swift test
```
