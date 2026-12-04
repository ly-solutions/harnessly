import AppKit
import Darwin
import IOKit
import IOKit.pwr_mgt
import MachO

func refused(_ code: String, _ message: String) -> Data {
    try! JSONSerialization.data(withJSONObject: [
        "version": HLAgentXPCVersion,
        "error": ["code": code, "message": message],
    ])
}

final class ReplyBox: @unchecked Sendable {
    private let lock = NSLock()
    private let ready = DispatchSemaphore(value: 0)
    private var data: Data?

    func finish(_ bytes: Data) {
        lock.lock()
        defer { lock.unlock() }
        guard data == nil else { return }
        data = bytes
        ready.signal()
    }

    func wait(until: DispatchTime) -> Data? {
        guard ready.wait(timeout: until) == .success else { return nil }
        lock.lock()
        defer { lock.unlock() }
        return data
    }
}

func agentAccess(_ payload: String) -> Data {
    guard let response = payload.withCString(hl_agent_access) else {
        return refused("ui_unavailable", "Access registry unavailable")
    }
    defer { hl_agent_free(response) }
    return Data(String(cString: response).utf8)
}

private final class AgentControl: NSObject, HLAgentControl {
    private weak var host: AgentHost?
    private weak var connection: NSXPCConnection?

    init(host: AgentHost, connection: NSXPCConnection) {
        self.host = host
        self.connection = connection
    }

    func attach(reply: @escaping @Sendable (UInt32) -> Void) {
        DispatchQueue.main.async {
            guard let host = self.host, let connection = self.connection else { return }
            host.attach(connection)
            reply(HLAgentXPCVersion)
        }
    }

    func permissions(_ request: Data, reply: @escaping (Data) -> Void) {
        DispatchQueue.main.async { reply(AgentMenu.workspacePermissions(request, prompt: false)) }
    }

    func requestPermission(_ request: Data, reply: @escaping (Data) -> Void) {
        DispatchQueue.main.async { reply(AgentMenu.workspacePermissions(request, prompt: true)) }
    }

    func access(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 16_384, let input = String(data: request, encoding: .utf8), !input.contains("\0"),
              let payload = (try? JSONSerialization.jsonObject(with: request)) as? [String: Any]
        else { reply(refused("invalid_request", "Invalid access request")); return }
        if payload["action"] as? String == "folders" {
            DispatchQueue.main.async { reply(AgentMenu.workspaceFolders(payload)) }
            return
        }
        reply(agentAccess(input))
    }

    @objc func desktopUpdate(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 4_096,
              let json = (try? JSONSerialization.jsonObject(with: request)) as? [String: Any],
              json.keys.count == 2, json.keys.contains("update"),
              let payload = try? JSONDecoder().decode(DesktopUpdateEnvelope.self, from: request),
              payload.version == HLAgentXPCVersion,
              payload.update.map({ !$0.version.isEmpty && $0.version.count <= 64 && $0.note.count <= 512 }) ?? true
        else {
            reply(refused("invalid_request", "Malformed desktop update"))
            return
        }
        DispatchQueue.main.async {
            guard let host = self.host, let connection = self.connection, host.isAttached(connection) else {
                reply(refused("ui_unavailable", "The desktop app is not attached"))
                return
            }
            AgentMenu.setDesktopUpdate(payload.update)
            reply(try! JSONSerialization.data(withJSONObject: ["version": HLAgentXPCVersion, "result": [:]]))
        }
    }

    private struct DesktopUpdateEnvelope: Decodable, Sendable {
        let version: UInt32
        let update: NotchUpdate?
    }

    func updateWorkspace(_ request: Data, reply: @escaping (Data) -> Void) {
        guard request.count <= 16_384, let input = String(data: request, encoding: .utf8), !input.contains("\0") else {
            reply(refused("invalid_request", "Malformed workspace update"))
            return
        }
        let response = input.withCString(hl_agent_update)
        guard let response else {
            reply(refused("ui_unavailable", "Workspace registry unavailable"))
            return
        }
        defer { hl_agent_free(response) }
        reply(Data(String(cString: response).utf8))
    }
}

private final class AgentHost: NSObject, NSXPCListenerDelegate, @unchecked Sendable {
    enum DecisionKind { case desktopOptIn, devicePermission }
    enum ContentKind { case question, attachment }

    private let requirement: String
    private let appURL: URL
    private let listener: NSXPCListener
    private var browser: NSXPCConnection?
    private var launching = false
    private var launchError = false

    init(requirement: String, appURL: URL) {
        self.requirement = requirement
        self.appURL = appURL
        self.listener = NSXPCListener(machServiceName: HLAgentMachService)
        super.init()
        listener.delegate = self
    }

    func start() {
        listener.resume()
    }

    func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection) -> Bool {
        guard connection.effectiveUserIdentifier == getuid() else { return false }
        connection.setCodeSigningRequirement(requirement)
        connection.exportedInterface = NSXPCInterface(with: HLAgentControl.self)
        connection.exportedObject = AgentControl(host: self, connection: connection)
        connection.remoteObjectInterface = NSXPCInterface(with: HLAppBrowser.self)
        let connectionID = ObjectIdentifier(connection)
        let lost: @Sendable () -> Void = { [weak self] in
            DispatchQueue.main.async {
                guard let self, let browser = self.browser, ObjectIdentifier(browser) == connectionID else { return }
                self.browser = nil
                AgentMenu.setDesktopUpdate(nil)
            }
        }
        connection.invalidationHandler = lost
        connection.interruptionHandler = lost
        connection.resume()
        return true
    }

    func isAttached(_ connection: NSXPCConnection) -> Bool { browser === connection }

    @MainActor
    func sendUpdateAction(_ action: NotchUpdateAction, version: String) {
        guard let browser,
              let remote = browser.remoteObjectProxyWithErrorHandler({ _ in }) as? HLAppBrowser,
              let request = try? JSONSerialization.data(withJSONObject: [
                  "version": HLAgentXPCVersion, "updateVersion": version, "action": action.rawValue
              ])
        else { return }
        remote.updateAction?(request, reply: { _ in })
    }

    @MainActor
    func attach(_ connection: NSXPCConnection) {
        launchError = false
        let previous = browser
        browser = connection
        if let previous, previous !== connection {
            previous.invalidate()
            AgentMenu.setDesktopUpdate(nil)
        }
    }

    @MainActor
    func interruptBrowser() {
        browser?.invalidate()
        browser = nil
        AgentMenu.setDesktopUpdate(nil)
    }

    @MainActor
    func sendContent(_ request: Data, kind: ContentKind, before deadline: DispatchTime, box: ReplyBox) {
        guard .now() < deadline, !launchError else {
            box.finish(refused("ui_unavailable", "The desktop app is unavailable"))
            return
        }
        if let browser {
            let proxy = browser.remoteObjectProxyWithErrorHandler { _ in
                box.finish(refused("outcome_unknown", "The answer was not confirmed"))
            } as? HLAppBrowser
            let selector = switch kind {
            case .question: #selector(HLAppBrowser.questionAnswer(_:reply:))
            case .attachment: #selector(HLAppBrowser.notchFileAttachment(_:reply:))
            }
            guard let proxy, proxy.responds(to: selector) else {
                box.finish(refused("ui_unavailable", "The desktop app does not support this notch action"))
                return
            }
            switch kind {
            case .question: proxy.questionAnswer?(request, reply: box.finish)
            case .attachment: proxy.notchFileAttachment?(request, reply: box.finish)
            }
            return
        }
        launchAppInBackground()
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(150)) {
            self.sendContent(request, kind: kind, before: deadline, box: box)
        }
    }

    @MainActor
    func invoke(_ request: Data, workspace: String, generation: UInt64, before deadline: DispatchTime, box: ReplyBox) {
        guard workspace.withCString({ hl_agent_can_dispatch($0, true, generation) }) else {
            box.finish(refused("ui_unavailable", "Browser access paused before dispatch"))
            return
        }
        guard .now() < deadline else {
            box.finish(refused("ui_unavailable", "Browser deadline expired before dispatch"))
            return
        }
        if let browser {
            guard let remote = browser.remoteObjectProxyWithErrorHandler({ _ in
                box.finish(refused("outcome_unknown", "Lost browser response. Check state before sending input."))
            }) as? HLAppBrowser else {
                box.finish(refused("ui_unavailable", "Browser XPC endpoint unavailable"))
                return
            }
            remote.invoke(request, reply: box.finish)
            return
        }
        if launchError {
            box.finish(refused("ui_unavailable", "The desktop app could not be started"))
            return
        }
        launchAppInBackground()
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(50)) {
            self.invoke(request, workspace: workspace, generation: generation, before: deadline, box: box)
        }
    }

    @MainActor
    private func launchAppInBackground() {
        guard !launching, NSRunningApplication.runningApplications(withBundleIdentifier: HLDesktopIdentifier).isEmpty
        else { return }
        launching = true
        let config = NSWorkspace.OpenConfiguration()
        config.activates = false
        config.arguments = [HLAgentBackgroundArgument]
        NSWorkspace.shared.openApplication(at: appURL, configuration: config) { _, error in
            DispatchQueue.main.async {
                self.launching = false
                self.launchError = error != nil
            }
        }
    }

    @MainActor
    func sendDesktopDecision(_ request: Data, reply: ReplyBox, before deadline: DispatchTime,
                             kind: DecisionKind = .desktopOptIn) {
        guard .now() < deadline else {
            reply.finish(refused("ui_unavailable", "The desktop app did not attach"))
            return
        }
        if let browser,
           let remote = browser.remoteObjectProxyWithErrorHandler({ _ in
               reply.finish(refused("ui_unavailable", "The signed app connection closed"))
           }) as? HLAppBrowser {
            switch kind {
            case .desktopOptIn:
                remote.desktopRequestDecision?(request, reply: reply.finish)
            case .devicePermission:
                remote.devicePermissionDecision?(request, reply: reply.finish)
            }
            return
        }
        launchAppInBackground()
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(150)) {
            self.sendDesktopDecision(request, reply: reply, before: deadline, kind: kind)
        }
    }

}

private var host: AgentHost?

@MainActor
func decideNotchPermission(_ id: NotchDesktopRequest.ID, device: String, decision: NotchDesktopDecision,
                           completion: @escaping (Bool) -> Void) {
    guard let host, let request = try? JSONSerialization.data(withJSONObject: [
        "version": HLAgentXPCVersion, "workspaceId": id.workspace, "deviceId": device,
        "requestId": id.request, "decision": decision.rawValue
    ]) else {
        completion(false)
        return
    }
    let response = ReplyBox()
    let expected = decision == .allow ? "allowed" : "denied"
    host.sendDesktopDecision(request, reply: response, before: .now() + .seconds(8), kind: .devicePermission)
    DispatchQueue.global(qos: .userInitiated).async {
        let data = response.wait(until: .now() + .seconds(40))
            .flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] }
        let result = data?["result"] as? [String: Any]
        DispatchQueue.main.async { completion(result?["state"] as? String == expected) }
    }
}

// Called by the local notch controls after the person presses a decision.
@MainActor
func decideDesktopRequest(workspaceId: String, requestId: String, decision: String, completion: @escaping (Bool) -> Void) {
    guard decision == "allow" || decision == "deny",
          let host, let snapshot = hl_agent_spaces() else {
        completion(false)
        return
    }
    defer { hl_agent_free(snapshot) }
    let data = Data(String(cString: snapshot).utf8)
    let now = Date().timeIntervalSince1970 * 1_000
    guard let state = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
          let spaces = state["spaces"] as? [[String: Any]],
          let space = spaces.first(where: { $0["id"] as? String == workspaceId }),
          let requests = space["desktopRequests"] as? [[String: Any]],
          requests.contains(where: {
              $0["requestId"] as? String == requestId && ($0["expiresAt"] as? Double ?? 0) > now
          }),
          let request = try? JSONSerialization.data(withJSONObject: [
              "version": HLAgentXPCVersion, "workspaceId": workspaceId, "requestId": requestId, "decision": decision,
          ]) else {
        completion(false)
        return
    }
    let expected = decision == "allow" ? "allowed" : "denied"
    let reply = ReplyBox()
    host.sendDesktopDecision(request, reply: reply, before: .now() + .seconds(8))
    DispatchQueue.global(qos: .userInitiated).async {
        let bytes = reply.wait(until: .now() + .seconds(30))
        let body = bytes.flatMap { try? JSONSerialization.jsonObject(with: $0) } as? [String: Any]
        let result = body?["result"] as? [String: Any]
        let accepted = result?["state"] as? String == expected
        DispatchQueue.main.async { completion(accepted) }
    }
}

@MainActor
func sendNotchAnswer(_ question: NotchQuestion, answers: [NotchItemAnswer], operation: UUID,
                     completion: @escaping (Bool) -> Void) {
    struct Request: Encodable {
        let version: UInt32
        let workspaceId: String
        let deviceId: String
        let machineId: String
        let conversationId: String
        let questionId: String
        let opId: UUID
        let answers: [NotchItemAnswer]
    }
    let target = question.target
    guard let host, let bytes = try? JSONEncoder().encode(Request(
        version: HLAgentXPCVersion, workspaceId: target.id.workspace, deviceId: question.deviceID, machineId: target.machine,
        conversationId: target.id.conversation, questionId: question.gate.id, opId: operation, answers: answers
    )) else {
        completion(false)
        return
    }
    let box = ReplyBox()
    host.sendContent(bytes, kind: .question, before: .now() + .seconds(8), box: box)
    waitForNotchReply(box, completion: completion)
}

@MainActor
func attachNotchFile(_ file: NotchFileDrop, target: NotchDropTarget, completion: @escaping (Bool) -> Void) {
    guard let host, let bytes = try? JSONSerialization.data(withJSONObject: [
        "version": HLAgentXPCVersion, "workspaceId": target.id.workspace, "deviceId": target.deviceID,
        "machineId": target.target.machine, "conversationId": target.id.conversation,
        "dropId": file.id.uuidString, "name": file.name
    ]) else {
        completion(false)
        return
    }
    let box = ReplyBox()
    host.sendContent(bytes, kind: .attachment, before: .now() + .seconds(8), box: box)
    waitForNotchReply(box, completion: completion)
}

private func waitForNotchReply(_ box: ReplyBox, completion: @escaping (Bool) -> Void) {
    DispatchQueue.global(qos: .userInitiated).async {
        let response = box.wait(until: .now() + .seconds(55))
            .flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] }
        let accepted = response?["version"] as? UInt32 == HLAgentXPCVersion
            && response?["result"] is [String: Any]
        DispatchQueue.main.async { completion(accepted) }
    }
}

@_cdecl("hl_app_browser")
func appBrowser(_ input: UnsafePointer<CChar>, _ space: UnsafePointer<CChar>, _ deadlineMs: UInt64, _ generation: UInt64) -> UnsafeMutablePointer<CChar>? {
    let nowMs = UInt64(Date().timeIntervalSince1970 * 1_000)
    guard deadlineMs > nowMs, deadlineMs - nowMs <= 60_000 else { return nil }
    let deadline = DispatchTime.now() + .milliseconds(Int(deadlineMs - nowMs))
    let request = Data(String(cString: input).utf8)
    let workspace = String(cString: space)
    let box = ReplyBox()
    DispatchQueue.main.async {
        guard let host else {
            box.finish(refused("ui_unavailable", "The signed app connection is unavailable"))
            return
        }
        host.invoke(request, workspace: workspace, generation: generation, before: deadline, box: box)
    }
    guard let output = box.wait(until: deadline), output.count <= 32 * 1024 * 1024,
          let json = String(data: output, encoding: .utf8), !json.contains("\0") else { return nil }
    return strdup(json)
}

@_cdecl("hl_app_free")
func appFree(_ output: UnsafeMutablePointer<CChar>) {
    free(output)
}

private final class AgentSleepMove {
    private let queue = DispatchQueue(label: "ru.harnessly.desktop.agent.sleep")
    private var connection: io_connect_t = 0
    private var notifier: io_object_t = 0
    private var port: IONotificationPortRef?
    private var fallback: NSObjectProtocol?

    init() {
        connection = IORegisterForSystemPower(Unmanaged.passUnretained(self).toOpaque(), &port, { ref, _, kind, argument in
            guard let ref else { return }
            let observer = Unmanaged<AgentSleepMove>.fromOpaque(ref).takeUnretainedValue()
            switch kind {
            case HLCanSystemSleep:
                IOAllowPowerChange(observer.connection, Int(bitPattern: argument))
            case HLSystemWillSleep:
                defer { IOAllowPowerChange(observer.connection, Int(bitPattern: argument)) }
                // The runtime has 15 seconds to complete opted-in, idle moves.
                // This queue is independent of the GUI and its immediate input stop.
                hl_agent_will_sleep()
            default:
                break
            }
        }, &notifier)
        if connection != 0, let port {
            IONotificationPortSetDispatchQueue(port, queue)
        } else {
            fallback = NSWorkspace.shared.notificationCenter.addObserver(
                forName: NSWorkspace.willSleepNotification, object: nil, queue: nil
            ) { [queue] _ in queue.async { hl_agent_will_sleep() } }
        }
    }

    func stop() {
        if let fallback { NSWorkspace.shared.notificationCenter.removeObserver(fallback) }
        if let port {
            IONotificationPortSetDispatchQueue(port, nil)
            queue.sync {
                if connection != 0 {
                    IODeregisterForSystemPower(&notifier)
                    IOServiceClose(connection)
                }
                IONotificationPortDestroy(port)
            }
        }
    }
}

@main
struct AgentMain {
    static func executableURL() -> URL? {
        // SMAppService passes the relative BundleProgram as argv[0].
        var size: UInt32 = 0
        _ = _NSGetExecutablePath(nil, &size)
        guard size > 0 else { return nil }
        var path = [CChar](repeating: 0, count: Int(size))
        guard _NSGetExecutablePath(&path, &size) == 0 else { return nil }
        return path.withUnsafeBufferPointer {
            URL(fileURLWithFileSystemRepresentation: $0.baseAddress!, isDirectory: false, relativeTo: nil)
                .resolvingSymlinksInPath()
        }
    }

    private static func applicationExecutable(in app: URL) -> URL? {
        // In the login item, Bundle.executableURL can point at the Agent itself.
        let contents = app.appendingPathComponent("Contents", isDirectory: true)
        guard let data = try? Data(contentsOf: contents.appendingPathComponent("Info.plist")),
              let info = try? PropertyListSerialization.propertyList(from: data, options: [], format: nil) as? [String: Any],
              info["CFBundleIdentifier"] as? String == HLDesktopIdentifier,
              let name = info["CFBundleExecutable"] as? String,
              !name.isEmpty, name != ".", name != "..", !name.contains("/"), !name.utf8.contains(0) else {
            return nil
        }
        let peer = contents.appendingPathComponent("MacOS", isDirectory: true).appendingPathComponent(name)
        guard peer.resolvingSymlinksInPath().path == peer.path else { return nil }
        return peer
    }

    @MainActor
    static func main() {
        // This path is used by the macOS CI smoke test before Developer ID signing.
        if CommandLine.arguments == [CommandLine.arguments[0], "--version"] {
            print("Harnessly Agent XPC \(HLAgentXPCVersion)")
            return
        }
        if CommandLine.arguments.count == 3, CommandLine.arguments[1] == "--mcp" {
            let root = try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                     appropriateFor: nil, create: false)
            let path = root?.appendingPathComponent("Harnessly Agent", isDirectory: true).path
            let ok = path?.withCString { root in
                CommandLine.arguments[2].withCString { hl_agent_stdio(root, $0) }
            } ?? false
            if !ok {
                fputs("The Harnessly Agent MCP socket is not available\n", stderr)
                exit(1)
            }
            return
        }
        let application = NSApplication.shared
        application.setActivationPolicy(.accessory)
        guard let executable = executableURL() else {
            fputs("Harnessly Agent could not resolve its executable path\n", stderr)
            exit(1)
        }
        let appURL = executable.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        guard let appBinary = applicationExecutable(in: appURL), appBinary.path != executable.path,
              let requirement = AgentXPCSigning.requirement(peerAt: appBinary, identifier: HLDesktopIdentifier),
              let root = try? FileManager.default.url(for: .applicationSupportDirectory, in: .userDomainMask,
                                                     appropriateFor: nil, create: true) else {
            fputs("Harnessly Agent requires a signed app bundle and a user data folder\n", stderr)
            exit(1)
        }
        let data = root.appendingPathComponent("Harnessly Agent", isDirectory: true)
        guard data.path.withCString(hl_agent_start) else {
            fputs("Harnessly Agent could not open its workspace registry\n", stderr)
            exit(1)
        }
        let service = AgentHost(requirement: requirement, appURL: appURL)
        host = service
        service.start()
        let menu = AgentMenu(
            auditURL: data.appendingPathComponent("activity.jsonl"), interruptBrowser: service.interruptBrowser,
            sendUpdateAction: service.sendUpdateAction(_:version:)
        )
        menu.install()
        let sleep = AgentSleepMove()
        defer { sleep.stop() }
        withExtendedLifetime(menu) {
            application.run()
        }
    }
}
