import Foundation
import ServiceManagement

@main
struct XPCLoginItemSmoke {
    enum Failure: Error {
        case unsignedAgent, serviceDisabled(Int), connectionClosed, timedOut, incompatibleVersion
        case access(String)
    }

    static func main() {
        do {
            try run()
            print("SMAppService launched the Agent and both signed XPC peers authenticated.")
        } catch {
            fputs("Login item smoke: \(error)\n", stderr)
            exit(1)
        }
    }

    private static func run() throws {
        let peer = Bundle.main.bundleURL.appendingPathComponent("Contents/MacOS/Harnessly Agent")
        guard let requirement = AgentXPCSigning.requirement(peerAt: peer, identifier: HLAgentMachService) else {
            throw Failure.unsignedAgent
        }
        let service = SMAppService.agent(plistName: "ru.harnessly.desktop.agent.plist")
        try service.register()
        defer { try? service.unregister() }
        guard service.status == .enabled else { throw Failure.serviceDisabled(service.status.rawValue) }
        let connection = NSXPCConnection(machServiceName: HLAgentMachService)
        connection.remoteObjectInterface = NSXPCInterface(with: HLAgentControl.self)
        connection.setCodeSigningRequirement(requirement)
        connection.resume()
        defer { connection.invalidate() }
        let ready = DispatchSemaphore(value: 0)
        var negotiatedVersion: UInt32?
        guard let proxy = connection.remoteObjectProxyWithErrorHandler({ error in
            fputs("Login item XPC: \(error)\n", stderr)
            ready.signal()
        }) as? HLAgentControl else {
            throw Failure.connectionClosed
        }
        proxy.attach { version in
            negotiatedVersion = version
            ready.signal()
        }
        let deadline = Date().addingTimeInterval(22)
        while ready.wait(timeout: .now()) != .success {
            guard Date() < deadline else { throw Failure.timedOut }
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        }
        guard let negotiatedVersion else { throw Failure.connectionClosed }
        guard negotiatedVersion == HLAgentXPCVersion else { throw Failure.incompatibleVersion }
        try verifyAccess(proxy, peer)
        try verifyBookmark()
    }

    private static func verifyBookmark() throws {
        let scratch = URL(fileURLWithPath: "/private/tmp", isDirectory: true)
            .appendingPathComponent(UUID().uuidString, isDirectory: true)
        let before = scratch.appendingPathComponent("before", isDirectory: true)
        let after = scratch.appendingPathComponent("after", isDirectory: true)
        try FileManager.default.createDirectory(at: before, withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: scratch) }
        guard let bookmark = before.path.withCString(createFolderBookmark) else {
            throw Failure.access("Could not create a bookmark for an approved directory")
        }
        defer { free(bookmark) }
        try FileManager.default.moveItem(at: before, to: after)
        guard let resolved = resolveFolderBookmark(bookmark) else {
            throw Failure.access("Folder bookmark did not resolve after rename")
        }
        defer { free(resolved) }
        guard String(cString: resolved) == after.path else {
            throw Failure.access("Folder bookmark did not follow the approved directory")
        }
        print("Folder bookmark resolved the approved directory after rename.")
    }

    private static func agentReply(_ payload: [String: Any], _ send: (Data, @escaping (Data) -> Void) -> Void) throws -> [String: Any] {
        let request = try JSONSerialization.data(withJSONObject: payload)
        let ready = DispatchSemaphore(value: 0)
        var response: Data?
        send(request) { bytes in
            response = bytes
            ready.signal()
        }
        let deadline = Date().addingTimeInterval(10)
        while ready.wait(timeout: .now()) != .success {
            guard Date() < deadline else { throw Failure.timedOut }
            RunLoop.main.run(until: Date().addingTimeInterval(0.1))
        }
        guard let response,
              let reply = try JSONSerialization.jsonObject(with: response) as? [String: Any],
              let result = reply["result"] as? [String: Any]
        else {
            let code = response.flatMap { try? JSONSerialization.jsonObject(with: $0) as? [String: Any] }
                .flatMap { $0["error"] as? [String: Any] }?["code"] as? String ?? "missing_response"
            throw Failure.access("Agent refused " + (payload["action"] as? String ?? "request") + " (" + code + ")")
        }
        return result
    }

    private static func tool(_ agent: URL, workspace: String, name: String, arguments: [String: Any] = [:]) throws -> [String: Any] {
        let frames: [[String: Any]] = [
            ["jsonrpc": "2.0", "id": 1, "method": "initialize", "params": ["protocolVersion": "2025-11-25"]],
            ["jsonrpc": "2.0", "method": "notifications/initialized"],
            ["jsonrpc": "2.0", "id": 2, "method": "tools/call",
                "params": ["name": name, "arguments": arguments]],
        ]
        let process = Process()
        process.executableURL = agent
        process.arguments = ["--mcp", workspace]
        let input = Pipe()
        let output = Pipe()
        process.standardInput = input
        process.standardOutput = output
        try process.run()
        for frame in frames {
            try input.fileHandleForWriting.write(contentsOf: JSONSerialization.data(withJSONObject: frame))
            try input.fileHandleForWriting.write(contentsOf: Data([10]))
        }
        try input.fileHandleForWriting.close()
        let bytes = output.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else { throw Failure.access("Local MCP failed") }
        for line in bytes.split(separator: 10) {
            if let reply = try JSONSerialization.jsonObject(with: Data(line)) as? [String: Any],
               reply["id"] as? Int == 2 { return reply }
        }
        throw Failure.access("Missing local MCP reply")
    }

    private static func verifyAccess(_ proxy: HLAgentControl, _ agent: URL) throws {
        let workspace = UUID().uuidString.lowercased()
        let base: [String: Any] = ["version": HLAgentXPCVersion, "workspaceId": workspace]
        func request(_ action: String, _ details: [String: Any] = [:]) -> [String: Any] {
            var values = base.merging(details) { _, value in value }
            values["action"] = action
            return values
        }
        let origin = "https://127.0.0.1:9"
        _ = try agentReply(request("upsert", ["origin": origin]), { proxy.updateWorkspace($0, reply: $1) })
        defer { _ = try? agentReply(request("remove"), { proxy.updateWorkspace($0, reply: $1) }) }
        _ = try agentReply(request("pair", ["origin": origin, "deviceId": "dv_access_smoke"]), { proxy.updateWorkspace($0, reply: $1) })
        let settings = try agentReply(request("list"), { proxy.access($0, reply: $1) })
        guard let policy = settings["policy"] as? [String: String],
              policy == ["files": "ask", "computerUse": "ask", "browser": "ask"] else {
            throw Failure.access("New workspace did not default to ask-on-use")
        }
        let folder = URL(fileURLWithPath: "/private/tmp", isDirectory: true)
            .appendingPathComponent(workspace, isDirectory: true)
        try FileManager.default.createDirectory(at: folder, withIntermediateDirectories: false)
        defer { try? FileManager.default.removeItem(at: folder) }
        let blocked = try tool(agent, workspace: workspace, name: "files_list", arguments: ["path": folder.path])
        let error = blocked["error"] as? [String: Any]
        let details = error?["data"] as? [String: Any]
        let pending = details?["permissionRequest"] as? [String: Any]
        guard details?["code"] as? String == "needs_permission", pending?["target"] as? String == folder.path,
              let id = pending?["requestId"] as? String else {
            throw Failure.access("Unapproved file tool did not produce a request")
        }
        let decision = try agentReply(request("decide", ["requestId": id, "decision": "allow"]), { proxy.access($0, reply: $1) })
        guard decision["state"] as? String == "allowed",
              try tool(agent, workspace: workspace, name: "files_list", arguments: ["path": folder.path])["result"] != nil
        else { throw Failure.access("Approved request did not enable the folder") }
        print("Signed XPC approved exactly the folder requested by local MCP.")

        let appsBlocked = try tool(agent, workspace: workspace, name: "computer_list_apps")
        let appError = appsBlocked["error"] as? [String: Any]
        let appDetails = appError?["data"] as? [String: Any]
        let appRequest = appDetails?["permissionRequest"] as? [String: Any]
        guard appDetails?["code"] as? String == "needs_permission",
              appRequest?["kind"] as? String == "computerUse",
              let computerID = appRequest?["requestId"] as? String else {
            throw Failure.access("Unapproved computer tool did not ask for computer use")
        }
        let computerDecision = try agentReply(request("decide", ["requestId": computerID, "decision": "allow"]), {
            proxy.access($0, reply: $1)
        })
        let appReply = try tool(agent, workspace: workspace, name: "computer_list_apps")
        guard computerDecision["state"] as? String == "allowed",
              let result = appReply["result"] as? [String: Any],
              let content = result["content"] as? [[String: Any]],
              let text = content.first?["text"] as? String,
              (try? JSONSerialization.jsonObject(with: Data(text.utf8))) is [[String: Any]] else {
            throw Failure.access("Approved computer use did not list apps")
        }
        print("Computer use requested access, then listed apps after signed XPC approval without prompting for TCC.")
    }
}
