import AppKit
import ApplicationServices
import Darwin

// The fixture substitutes the app's workspace setup and menu bar. The Unix
// listener, tool catalog, workspace authorization and Swift engine are real.
@main
struct ComputerMCPFixture {
    @MainActor
    static func main() throws {
        let args = CommandLine.arguments
        guard args.count == 4 else { exit(64) }
        let root = args[2]
        let workspace = args[3]
        if args[1] == "--mcp" {
            let connected = root.withCString { path in workspace.withCString { hl_agent_stdio(path, $0) } }
            if !connected { exit(1) }
            return
        }
        guard args[1] == "--serve" else { exit(64) }
        guard AXIsProcessTrusted(), CGPreflightScreenCaptureAccess() else {
            print("SKIP GUI benchmark: Accessibility or Screen Recording unavailable to the fixture")
            exit(77)
        }
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        guard root.withCString(hl_agent_start) else { throw Failure.setup("Could not start the test Agent") }
        let origin = "https://127.0.0.1:9"
        try update(workspace, action: "upsert", extra: ["origin": origin])
        defer { try? update(workspace, action: "remove", extra: [:]) }
        try update(workspace, action: "pair", extra: ["origin": origin, "deviceId": "dv_" + "computer_fixture"])
        let grant = try encode(["id": workspace, "kind": "computer", "enabled": true])
        guard grant.withCString(hl_agent_grant) else { throw Failure.setup("Could not enable the test workspace") }
        ComputerUse.shared.observeSession()
        try Data().write(to: URL(fileURLWithPath: root).appendingPathComponent("ready"))

        signal(SIGTERM, SIG_IGN)
        let stop = DispatchSource.makeSignalSource(signal: SIGTERM, queue: .main)
        stop.setEventHandler {
            try? update(workspace, action: "remove", extra: [:])
            exit(0)
        }
        stop.resume()
        withExtendedLifetime(stop) { app.run() }
    }

    private static func update(_ id: String, action: String, extra: [String: Any]) throws {
        var object = extra
        object["version"] = HLAgentXPCVersion
        object["workspaceId"] = id
        object["action"] = action
        let request = try encode(object)
        guard let response = request.withCString(hl_agent_update) else { throw Failure.setup("Workspace update returned no response") }
        defer { hl_agent_free(response) }
        let bytes = Data(String(cString: response).utf8)
        guard let reply = try JSONSerialization.jsonObject(with: bytes) as? [String: Any], reply["error"] == nil else {
            throw Failure.setup("Could not \(action) the fixture workspace")
        }
    }

    private static func encode(_ object: [String: Any]) throws -> String {
        String(decoding: try JSONSerialization.data(withJSONObject: object), as: UTF8.self)
    }

    private enum Failure: Error { case setup(String) }
}

@_cdecl("hl_app_browser")
func fixtureBrowser(_ bytes: UnsafePointer<CChar>, _ workspace: UnsafePointer<CChar>,
                    _ deadline: UInt64, _ generation: UInt64) -> UnsafeMutablePointer<CChar>? { nil }

@_cdecl("hl_app_free")
func fixtureFree(_ text: UnsafeMutablePointer<CChar>) { free(text) }

@_cdecl("hl_app_state_changed")
func fixtureStateChanged() {}

@MainActor
enum AgentMenu {
    static func stopFromShield() { hl_agent_pause(true) }
}

func refused(_ code: String, _ message: String) -> Data {
    // Rust converts the Swift refusal envelope to the standard MCP error block.
    try! JSONSerialization.data(withJSONObject: ["version": HLAgentXPCVersion, "error": ["code": code, "message": message]])
}

final class ReplyBox: @unchecked Sendable {
    private let signal = DispatchSemaphore(value: 0)
    private var data: Data?

    func finish(_ bytes: Data) {
        data = bytes
        signal.signal()
    }

    func wait(until deadline: DispatchTime) -> Data? {
        signal.wait(timeout: deadline) == .success ? data : nil
    }
}
