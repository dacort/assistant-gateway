import HelperCore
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
                MessagesSection(model: model)
                BrowserSection(model: model)
                LogSection(model: model)
            } else {
                PairSection(model: model)
            }
        }
        .formStyle(.grouped)
        .frame(width: 520)
        .frame(minHeight: 260, maxHeight: 680)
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

private struct MessagesSection: View {
    @Bindable var model: AppModel
    @State private var filter = ""

    private var shown: [MessagesModule.Choice] {
        filter.isEmpty ? model.chats : model.chats.filter { $0.name.localizedStandardContains(filter) }
    }

    var body: some View {
        Section {
            if model.messagesFolder == nil {
                LabeledContent("Assistants can't read your messages yet.") {
                    Button("Allow Reading Messages…") { model.chooseMessagesFolder() }
                }
            } else {
                Toggle("Assistants can search and read messages", isOn: $model.messagesOn)
                Picker("How far back", selection: $model.messageDays) {
                    Text("30 days").tag(30)
                    Text("90 days").tag(90)
                    Text("1 year").tag(365)
                    Text("Everything").tag(0)
                }
                Toggle("Leave out conversations you never replied to", isOn: $model.hideUnanswered)
                DisclosureGroup("Conversations kept private: \(model.hiddenChats.count)") {
                    TextField("Find", text: $filter, prompt: Text("Name or number"))
                    ForEach(shown.prefix(50)) { chat in
                        Toggle(
                            chat.name,
                            isOn: Binding {
                                model.hiddenChats.contains(chat.id)
                            } set: { hidden in
                                if hidden { model.hiddenChats.insert(chat.id) } else { model.hiddenChats.remove(chat.id) }
                            })
                    }
                    if shown.count > 50 { Text("Type a name to find the rest.").foregroundStyle(.secondary) }
                }
                if !model.contactsAllowed {
                    LabeledContent("Conversations show numbers, not names.") {
                        Button("Use Contacts…") { model.askForContacts() }
                    }
                }
                Button("Stop Reading Messages") { model.forgetMessagesFolder() }
            }
        } header: {
            Text("Messages")
        } footer: {
            Text(
                "Read-only. Messages that look like they hold a sign-in code or a password link are held back. A new conversation is shared once you reply in it, unless you keep it private here."
            )
        }
        .onAppear { model.loadChats() }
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
