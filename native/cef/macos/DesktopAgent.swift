import Foundation
import ServiceManagement
import UserNotifications

typealias ByteReply = @convention(c) (UnsafeRawPointer?, Int, UnsafeMutableRawPointer?) -> Void

// XPC may report a connection error and finish an invocation concurrently.
private final class ReplyOnce: @unchecked Sendable {
    private let lock = NSLock()
    private var sent = false
    private let reply: (Data) -> Void

    init(_ reply: @escaping (Data) -> Void) { self.reply = reply }

    func send(_ data: Data) {
        lock.lock()
        let first = !sent
        sent = true
        lock.unlock()
        if first { reply(data) }
    }
}

private func refused(_ message: String) -> Data {
    (try? JSONSerialization.data(withJSONObject: [
        "version": 1, "error": ["code": "ui_unavailable", "message": message],
    ])) ?? Data()
}

private final class IncomingReply: @unchecked Sendable {
    let finish: (Data) -> Void
    init(_ finish: @escaping (Data) -> Void) { self.finish = finish }
}

private func browserReply(_ data: UnsafeRawPointer?, _ count: Int, _ opaque: UnsafeMutableRawPointer?) {
    guard let opaque else { return }
    let reply = Unmanaged<IncomingReply>.fromOpaque(opaque).takeRetainedValue()
    reply.finish(data.map { Data(bytes: $0, count: count) } ?? refused("Browser reply unavailable"))
}

private final class DesktopBrowser: NSObject, HLAppBrowser {
    func invoke(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 256 * 1024 else { reply(refused("Browser request too large")); return }
        let response = Unmanaged.passRetained(IncomingReply(reply)).toOpaque()
        request.withUnsafeBytes { bytes in
            hl_cef_invoke_browser(bytes.baseAddress, bytes.count, browserReply, response)
        }
    }
    @objc func desktopRequestDecision(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 1_024 else { reply(refused("Desktop request is too large")); return }
        let response = Unmanaged.passRetained(IncomingReply(reply)).toOpaque()
        request.withUnsafeBytes { bytes in
            hl_cef_desktop_request_decision(bytes.baseAddress, bytes.count, browserReply, response)
        }
    }

}

private final class DesktopAgent: @unchecked Sendable {
    static let shared = DesktopAgent()
    private let lock = NSLock()
    private let browser = DesktopBrowser()
    private var connection: NSXPCConnection?

    func connect() -> NSXPCConnection? {
        lock.lock()
        defer { lock.unlock() }
        if let connection { return connection }
        let agent = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/Harnessly Agent")
        guard let requirement = AgentXPCSigning.requirement(peerAt: agent, identifier: "ru.harnessly.desktop.agent") else {
            return nil
        }
        let connection = NSXPCConnection(machServiceName: HLAgentMachService, options: [])
        connection.remoteObjectInterface = NSXPCInterface(with: HLAgentControl.self)
        connection.exportedInterface = NSXPCInterface(with: HLAppBrowser.self)
        connection.exportedObject = browser
        connection.setCodeSigningRequirement(requirement)
        connection.invalidationHandler = { [weak self, weak connection] in
            guard let self, let connection else { return }
            self.lock.lock()
            if self.connection === connection { self.connection = nil }
            self.lock.unlock()
        }
        connection.interruptionHandler = { [weak connection] in connection?.invalidate() }
        self.connection = connection
        connection.resume()
        return connection
    }
}

@_cdecl("hl_cef_start_agent")
func startAgent() {
    DispatchQueue.main.async {
        let service = SMAppService.agent(plistName: "ru.harnessly.desktop.agent.plist")
        let before = service.status
        if before != .enabled {
            do {
                try service.register()
            } catch {
                let problem = error as NSError
                fputs("Harnessly Agent registration failed (status \(before.rawValue), \(problem.domain) \(problem.code))\n", stderr)
            }
        }
        fputs("Harnessly Agent registration status: \(service.status.rawValue)\n", stderr)
        UNUserNotificationCenter.current().delegate = DesktopNotificationDelegate.shared
    }
}

@_cdecl("hl_cef_agent_call")
func agentCall(
    _ operation: Int32,
    _ bytes: UnsafeRawPointer?,
    _ count: Int,
    _ callback: ByteReply,
    _ context: UnsafeMutableRawPointer?
) {
    let once = ReplyOnce { data in
        data.withUnsafeBytes { callback($0.baseAddress, $0.count, context) }
    }
    guard let bytes, let connection = DesktopAgent.shared.connect() else {
        once.send(refused("Harnessly Agent is unavailable"))
        return
    }
    let request = Data(bytes: bytes, count: count)
    let proxy = connection.remoteObjectProxyWithErrorHandler { _ in
        once.send(refused("Harnessly Agent connection closed"))
    } as? HLAgentControl
    guard let proxy else { once.send(refused("Harnessly Agent protocol is unavailable")); return }
    let access = operation == 4 ? (try? JSONSerialization.jsonObject(with: request)) as? [String: Any] : nil
    let isInteractive = operation == 3 || (access?["action"] as? String) == "folders"
    let timeout: TimeInterval = isInteractive ? 120 : 15
    DispatchQueue.global().asyncAfter(deadline: .now() + timeout) {
        once.send(refused("Harnessly Agent did not reply"))
    }
    proxy.attach { version in
        guard version == HLAgentXPCVersion else { once.send(refused("Harnessly Agent protocol mismatch")); return }
        switch operation {
        case 1: proxy.updateWorkspace(request) { once.send($0) }
        case 2: proxy.permissions(request) { once.send($0) }
        case 3: proxy.requestPermission(request) { once.send($0) }
        case 4: proxy.access(request) { once.send($0) }
        default: once.send(refused("Unknown Agent operation"))
        }
    }
}

private final class DesktopNotificationDelegate: NSObject, UNUserNotificationCenterDelegate {
    static let shared = DesktopNotificationDelegate()
    func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completion: @escaping () -> Void
    ) {
        defer { completion() }
        if response.actionIdentifier == UNNotificationDefaultActionIdentifier,
           let data = try? JSONSerialization.data(withJSONObject: response.notification.request.content.userInfo) {
            data.withUnsafeBytes { hl_cef_notification_open($0.baseAddress, $0.count) }
        }
    }
}

@_cdecl("hl_cef_notify")
func notify(_ bytes: UnsafeRawPointer?, _ count: Int) -> Bool {
    guard let bytes,
          var info = (try? JSONSerialization.jsonObject(with: Data(bytes: bytes, count: count))) as? [String: String],
          let title = info.removeValue(forKey: "title"),
          let body = info.removeValue(forKey: "body")
    else { return false }
    let content = UNMutableNotificationContent()
    content.title = String(title.prefix(200))
    content.body = String(body.prefix(1000))
    content.userInfo = info
    let center = UNUserNotificationCenter.current()
    center.requestAuthorization(options: [.alert, .sound, .badge]) { granted, _ in
        guard granted else { return }
        let id = (info["workspaceId"] ?? "") + ":" + (info["conversationId"] ?? UUID().uuidString)
        center.add(UNNotificationRequest(identifier: id, content: content, trigger: nil))
    }
    return true
}
