import Foundation
import ServiceManagement

@main
struct XPCLoginItemSmoke {
    enum Failure: Error {
        case unsignedAgent, serviceDisabled(Int), connectionClosed, timedOut, incompatibleVersion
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
    }
}
