import SwiftUI

@main
struct AssistantGatewayApp: App {
    @State private var model = AppModel()

    var body: some Scene {
        Window("Assistant Gateway", id: "main") {
            MainWindow(model: model)
        }
        .windowResizability(.contentSize)
        // Nothing to see at login once it's set up; the menu bar has it.
        .defaultLaunchBehavior(model.pairing == nil ? .presented : .suppressed)
        .restorationBehavior(.disabled)

        MenuBarExtra {
            StatusMenu(model: model)
        } label: {
            Image(systemName: model.symbol)
                .accessibilityLabel("Assistant Gateway, " + model.status)
        }
    }
}

struct StatusMenu: View {
    let model: AppModel
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Text(model.status)
        if model.pairing != nil {
            Toggle("Share with assistants", isOn: Binding { !model.paused } set: { model.paused = !$0 })
        }
        if model.browserOn {
            Button(model.handedOff ? "Go to Browser" : "Take Over Browser") { model.showBrowser() }
        }
        Divider()
        Button("Settings…") {
            openWindow(id: "main")
            NSApp.activate()
        }
        .keyboardShortcut(",")
        Button("Quit Assistant Gateway") { NSApp.terminate(nil) }
            .keyboardShortcut("q")
    }
}
