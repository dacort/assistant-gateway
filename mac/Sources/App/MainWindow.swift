import SwiftUI

struct MainWindow: View {
    @Bindable var model: AppModel

    var body: some View {
        Form {
            if let problem = model.problem {
                Section { Label(problem, systemImage: "exclamationmark.triangle").foregroundStyle(.red) }
            }
            if let pairing = model.pairing {
                Section("Gateway") {
                    LabeledContent(pairing.gateway.host() ?? "", value: model.status)
                    if case .offline(let reason) = model.state, !model.paused {
                        Text(reason).foregroundStyle(.secondary)
                    }
                    Toggle("Share with assistants", isOn: Binding { !model.paused } set: { model.paused = !$0 })
                    Toggle("Open at login", isOn: $model.opensAtLogin)
                    UnpairButton(model: model)
                }
                NotesSection(model: model)
                BrowserSection(model: model)
                LogSection(model: model)
            } else {
                PairSection(model: model)
            }
        }
        .formStyle(.grouped)
        .frame(width: 520)
        .frame(minHeight: 260, maxHeight: 680)
        .onAppear { model.settingsOpen = true }
        .onDisappear { model.settingsOpen = false }
    }
}

private struct PairSection: View {
    let model: AppModel
    @State private var address = ""
    @State private var code = ""
    @State private var working = false

    var body: some View {
        Section {
            TextField("Gateway", text: $address, prompt: Text("gateway.example.com"))
            TextField("Pairing code", text: $code, prompt: Text("ABCDE-FGHJK"))
            HStack {
                Spacer()
                Button("Pair") {
                    working = true
                    Task {
                        await model.pair(address: address, code: code)
                        working = false
                    }
                }
                .keyboardShortcut(.defaultAction)
                .disabled(address.isEmpty || code.isEmpty || working)
            }
        } header: {
            Text("Pair with your gateway")
        } footer: {
            Text("On your gateway's Home page, choose Add a Mac to get a code.")
        }
    }
}

private struct UnpairButton: View {
    let model: AppModel
    @State private var asking = false

    var body: some View {
        Button("Unpair this Mac…") { asking = true }
            .confirmationDialog("Unpair this Mac?", isPresented: $asking) {
                Button("Unpair", role: .destructive) { model.unpair() }
            } message: {
                Text("Assistants can't use this Mac until you pair it again. Its browser is signed out of all sites.")
            }
    }
}

private struct NotesSection: View {
    @Bindable var model: AppModel
    @State private var choosing = true

    var body: some View {
        Section {
            if model.notesFolder == nil {
                LabeledContent("Assistants can't read your notes yet.") {
                    Button("Allow Reading Notes…") { model.chooseNotesFolder() }
                }
            } else {
                if !model.folders.isEmpty {
                    DisclosureGroup("Folders to share: \(model.folders.count { model.sharedFolders.contains($0.id) })", isExpanded: $choosing) {
                        Button("Share All") { model.sharedFolders = Set(model.folders.map(\.id)) }
                        ForEach(model.folders, id: \.id) { folder in
                            Toggle(
                                folder.path,
                                isOn: Binding {
                                    model.sharedFolders.contains(folder.id)
                                } set: { shared in
                                    if shared { model.sharedFolders.insert(folder.id) } else { model.sharedFolders.remove(folder.id) }
                                })
                        }
                    }
                }
                Toggle("Assistants can search and read these folders", isOn: $model.notesOn)
                    .disabled(model.sharedFolders.isEmpty && !model.notesOn)
                Button("Stop Reading Notes") { model.forgetNotesFolder() }
            }
        } header: {
            Text("Notes")
        } footer: {
            Text("Read-only. Locked and recently deleted notes are never shared. Folders you add later stay private until you turn them on here.")
        }
    }
}

private struct BrowserSection: View {
    @Bindable var model: AppModel
    @State private var asking = false

    var body: some View {
        Section {
            Toggle("Assistants can use their own browser", isOn: $model.browserOn)
            if model.browserOn {
                Button(model.handedOff ? "Go to Browser" : "Take Over Browser") { model.showBrowser() }
                Button("Sign Out of All Sites…") { asking = true }
                    .confirmationDialog("Sign out of all sites?", isPresented: $asking) {
                        Button("Sign Out", role: .destructive) { model.signOutOfBrowser() }
                    } message: {
                        Text("This closes the agent browser's pages and deletes its cookies and saved data. Your own browser isn't touched.")
                    }
            }
        } header: {
            Text("Browser")
        } footer: {
            Text(
                "It's separate from your own browser and works out of sight. Assistants can use any site you sign in to there. It comes forward for sign-ins and payments, and refuses buttons it recognizes as placing an order. Pages opened in it appear in the gateway's Activity."
            )
        }
    }
}

private struct LogSection: View {
    let model: AppModel

    var body: some View {
        Section("Recent requests") {
            if model.log.isEmpty {
                Text("Nothing yet.").foregroundStyle(.secondary)
            }
            ForEach(model.log.prefix(20)) { entry in
                LabeledContent {
                    Text(entry.time, format: .dateTime.month().day().hour().minute())
                } label: {
                    Text("\(entry.assistant): \(entry.tool)")
                    Text(entry.outcome)
                }
            }
        }
    }
}
