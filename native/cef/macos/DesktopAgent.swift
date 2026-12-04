import AppKit
import Foundation
import ServiceManagement
import UserNotifications

typealias ByteReply = @convention(c) (UnsafeRawPointer?, Int, UnsafeMutableRawPointer?) -> Void

@_cdecl("hl_cef_diagnostics_display_rate")
func diagnosticsDisplayRate(_ handle: UnsafeRawPointer) -> UInt32 {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    return UInt32(window.screen?.maximumFramesPerSecond ?? NSScreen.main?.maximumFramesPerSecond ?? 0)
}

@_cdecl("hl_cef_diagnostics_clipboard")
func diagnosticsClipboard(_ text: UnsafePointer<CChar>) {
    let pasteboard = NSPasteboard.general
    pasteboard.clearContents()
    pasteboard.setString(String(cString: text), forType: .string)
}

// XPC may report a connection error and finish an invocation concurrently.
private final class ReplyOnce: @unchecked Sendable {
    private let lock = NSLock()
    private var sent = false
    private let reply: (Data) -> Void

    init(_ reply: @escaping (Data) -> Void) { self.reply = reply }

    func send(_ data: @autoclosure () -> Data) {
        lock.lock()
        let first = !sent
        sent = true
        lock.unlock()
        if first { reply(data()) }
    }
}

private func refused(_ message: String, code: String = "ui_unavailable") -> Data {
    (try? JSONSerialization.data(withJSONObject: [
        "version": 1, "error": ["code": code, "message": message],
    ])) ?? Data()
}

private func moveRequired() -> Data {
    refused(DesktopInstallation.actionTitle, code: DesktopInstallation.refusalCode)
}

private func connectionFailure(_ message: String) -> Data {
    DesktopInstallation.launchdConfigurationFailed() ? moveRequired() : refused(message)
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
    func updateAction(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 1024,
              let value = try? JSONSerialization.jsonObject(with: request) as? [String: Any],
              value.count == 3, value["version"] as? UInt32 == HLAgentXPCVersion,
              let version = value["updateVersion"] as? String, !version.isEmpty,
              version.utf8.count <= 64, !version.utf8.contains(0),
              let action = value["action"] as? String,
              ["restart", "onQuit", "dismiss"].contains(action) else {
            reply(refused("Invalid desktop update action"))
            return
        }
        DispatchQueue.main.async {
            if hl_cef_update_action(version, action) {
                reply(Data(#"{"version":1,"result":{}}"#.utf8))
            } else {
                reply(refused("The requested update is no longer ready"))
            }
        }
    }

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

    @objc func devicePermissionDecision(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 1_024 else { reply(refused("Permission request is too large")); return }
        let response = Unmanaged.passRetained(IncomingReply(reply)).toOpaque()
        request.withUnsafeBytes { bytes in
            hl_cef_device_permission_decision(bytes.baseAddress, bytes.count, browserReply, response)
        }
    }

    @objc func questionAnswer(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 64 * 1024 else { reply(refused("Question answer is too large")); return }
        let response = Unmanaged.passRetained(IncomingReply(reply)).toOpaque()
        request.withUnsafeBytes { bytes in
            hl_cef_answer_question(bytes.baseAddress, bytes.count, browserReply, response)
        }
    }

    @objc func notchFileAttachment(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 4_096 else { reply(refused("Attachment metadata is too large")); return }
        let response = Unmanaged.passRetained(IncomingReply(reply)).toOpaque()
        request.withUnsafeBytes { bytes in
            hl_cef_attach_notch_file(bytes.baseAddress, bytes.count, browserReply, response)
        }
    }
}

private final class DesktopAgent: @unchecked Sendable {
    static let shared = DesktopAgent()
    private let lock = NSLock()
    private let browser = DesktopBrowser()
    private var connection: NSXPCConnection?

    func connect() -> NSXPCConnection? {
        guard !DesktopInstallation.needsMove() else { return nil }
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

// All state and sends run on the main queue. Read the current snapshot after
// attach so a slower handshake cannot overwrite a dismissal with stale data.
private final class DesktopUpdatePublisher: @unchecked Sendable {
    static let shared = DesktopUpdatePublisher()
    private var snapshot: Data?
    private var refresh: Timer?

    func set(version: String?, note: String) {
        let update: Any = version.map { ["version": $0, "note": note] as Any } ?? NSNull()
        snapshot = try? JSONSerialization.data(withJSONObject: [
            "version": HLAgentXPCVersion, "update": update,
        ])
        refresh?.invalidate()
        refresh = version == nil ? nil : Timer.scheduledTimer(withTimeInterval: 60, repeats: true) { [weak self] _ in
            self?.publish()
        }
        publish()
    }

    private func publish() {
        guard snapshot != nil, let connection = DesktopAgent.shared.connect(),
              let agent = connection.remoteObjectProxyWithErrorHandler({ _ in }) as? HLAgentControl else { return }
        agent.attach { version in
            guard version == HLAgentXPCVersion else { return }
            DispatchQueue.main.async {
                if let snapshot = self.snapshot { agent.desktopUpdate?(snapshot) { _ in } }
            }
        }
    }
}

@_cdecl("hl_cef_publish_update")
func publishUpdate(_ version: UnsafePointer<CChar>?, _ note: UnsafePointer<CChar>?) {
    let version = version.map { String(cString: $0) }
    let note = note.map { String(cString: $0) } ?? ""
    DispatchQueue.main.async { DesktopUpdatePublisher.shared.set(version: version, note: note) }
}

@_cdecl("hl_cef_start_agent")
func startAgent() {
    DispatchQueue.main.async {
        UNUserNotificationCenter.current().delegate = DesktopNotificationDelegate.shared
        if DesktopInstallation.needsMove() {
            DesktopInstallation.showPrompt()
            return
        }
        let service = SMAppService.agent(plistName: DesktopInstallation.serviceName)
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
        // A fresh registration is followed by the existing pairing handshake.
        // Only a running Agent can have opened the app in the background.
        guard before == .enabled || CommandLine.arguments.contains(HLAgentBackgroundArgument) else { return }
        let connection = DesktopAgent.shared.connect()
        let agent = connection?.remoteObjectProxyWithErrorHandler({ _ in }) as? HLAgentControl
        agent?.attach { _ in }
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
    if DesktopInstallation.needsMove() {
        once.send(moveRequired())
        return
    }
    guard let bytes, let connection = DesktopAgent.shared.connect() else {
        once.send(refused("Harnessly Agent is unavailable"))
        return
    }
    let request = Data(bytes: bytes, count: count)
    let proxy = connection.remoteObjectProxyWithErrorHandler { _ in
        once.send(connectionFailure("Harnessly Agent connection closed"))
    } as? HLAgentControl
    guard let proxy else { once.send(refused("Harnessly Agent protocol is unavailable")); return }
    let access = operation == 4 ? (try? JSONSerialization.jsonObject(with: request)) as? [String: Any] : nil
    let isInteractive = operation == 3 || (access?["action"] as? String) == "folders"
    let traceHandshake = ProcessInfo.processInfo.environment["HARNESSLY_CEF_ONBOARDING_SMOKE"] != nil
    let timeout: TimeInterval = isInteractive ? 120 : 15
    DispatchQueue.global().asyncAfter(deadline: .now() + timeout) {
        once.send(connectionFailure("Harnessly Agent did not reply"))
    }
    if traceHandshake { fputs("Harnessly Agent XPC: attaching for operation \(operation)\n", stderr) }
    proxy.attach { version in
        if traceHandshake { fputs("Harnessly Agent XPC: attached for operation \(operation)\n", stderr) }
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
