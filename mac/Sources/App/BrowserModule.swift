import BrowserKit
import Foundation
import HelperCore
import UserNotifications

/// Answers browser_* calls with the agent's own browser.
struct BrowserModule: HelperModule {
    let name = "Browser"
    let tools = AgentBrowser.toolNames
    let browser: AgentBrowser
    /// Hears who is calling, since the browser's events only have the ID.
    let onCaller: @MainActor @Sendable (Caller) -> Void

    func call(_ tool: String, args: Data, caller: Caller) async throws -> Data {
        await onCaller(caller)
        do { return try await browser.call(tool, args: args, client: caller.clientID) } catch let error as BrowserToolError {
            throw ToolError(code: error.code, message: error.message)
        }
    }
}

/// Tells the user when an assistant needs them in the browser, since its
/// window comes forward without taking the keyboard.
@MainActor
final class HandoffAlert: NSObject, UNUserNotificationCenterDelegate {
    private static let id = "handoff"
    private let center = UNUserNotificationCenter.current()
    var onOpen: () -> Void = {}

    override init() {
        super.init()
        center.delegate = self
    }

    func askPermission() {
        Task { _ = try? await center.requestAuthorization(options: [.alert, .sound]) }
    }

    func show(reason: String, host: String?) {
        let content = UNMutableNotificationContent()
        content.title = "An assistant needs you " + (host.map { "on \($0)" } ?? "in the browser")
        content.body = reason
        content.sound = .default
        center.add(UNNotificationRequest(identifier: Self.id, content: content, trigger: nil))
    }

    func clear() { center.removeDeliveredNotifications(withIdentifiers: [Self.id]) }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter, willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions { [.banner, .sound] }

    nonisolated func userNotificationCenter(_ center: UNUserNotificationCenter, didReceive response: UNNotificationResponse) async {
        await MainActor.run { onOpen() }
    }
}
