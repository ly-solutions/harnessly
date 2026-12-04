import Darwin
import Foundation

enum DesktopLegacyAgent {
    static let label = "ru.harnessly.desktop.agent"
    static var domain: String { "gui/\(getuid())" }

    private static var installation: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents/\(label).adhoc.plist")
    }

    private static var executable: URL {
        Bundle.main.bundleURL.resolvingSymlinksInPath()
            .appendingPathComponent("Contents/MacOS/Harnessly Agent")
    }

    private static func configuration(program: String) -> [String: Any] {
        [
            "Label": label,
            "Program": program,
            "MachServices": [label: true],
            "RunAtLoad": true,
            "LimitLoadToSessionType": "Aqua",
            "ProcessType": "Interactive",
        ]
    }

    private static func managedExecutable() -> String? {
        let url = installation
        guard let attributes = try? FileManager.default.attributesOfItem(atPath: url.path),
              attributes[.type] as? FileAttributeType == .typeRegular,
              (attributes[.ownerAccountID] as? NSNumber)?.uint32Value == getuid(),
              let data = try? Data(contentsOf: url), data.count <= 4_096,
              let plist = try? PropertyListSerialization.propertyList(from: data, format: nil) as? [String: Any],
              let program = plist["Program"] as? String, program.hasPrefix("/"),
              (plist as NSDictionary).isEqual(configuration(program: program) as NSDictionary) else { return nil }
        let path = URL(fileURLWithPath: program).standardizedFileURL
        guard Array(path.pathComponents.suffix(3)) == ["Contents", "MacOS", "Harnessly Agent"] else { return nil }
        let bundle = path.deletingLastPathComponent().deletingLastPathComponent().deletingLastPathComponent()
        guard bundle.pathExtension == "app", !DesktopInstallation.needsMove(bundle) else { return nil }
        return path.path
    }

    // Keep an installed ad-hoc job across app restarts, including when a person
    // has stopped it. A Developer ID app retires only this app's legacy job.
    static func reconcile(adHoc: Bool, activePlist: @autoclosure () -> String?) throws -> Bool {
        guard let program = managedExecutable() else { return false }
        if adHoc && program == executable.path { return true }
        let url = installation
        if let activePlist = activePlist(),
           URL(fileURLWithPath: activePlist).standardizedFileURL == url.standardizedFileURL {
            try requireSuccess(["bootout", domain, url.path])
        }
        try FileManager.default.removeItem(at: url)
        fputs("Harnessly Agent: retired the ad hoc LaunchAgent\n", stderr)
        return false
    }

    static func canActivate() -> Bool {
        AgentXPCSigning.currentInstallIsAdHoc() && !DesktopInstallation.needsMove() && hasVerifiedPeer()
    }

    static func hasVerifiedPeer() -> Bool {
        AgentXPCSigning.requirement(peerAt: executable, identifier: label) != nil
    }

    static func activate() throws {
        let url = installation
        let dir = url.deletingLastPathComponent()
        let files = FileManager.default
        let staged = dir.appendingPathComponent(".harnessly-\(UUID().uuidString)")
        try files.createDirectory(at: dir, withIntermediateDirectories: true)
        let data = try PropertyListSerialization.data(fromPropertyList: configuration(program: executable.path), format: .xml, options: 0)
        defer { try? files.removeItem(at: staged) }
        try data.write(to: staged)
        // moveItem refuses an occupied destination, including another app's job.
        try files.moveItem(at: staged, to: url)
        do {
            try requireSuccess(["bootstrap", domain, url.path])
        } catch {
            if managedExecutable() == executable.path { try? files.removeItem(at: url) }
            throw error
        }
        fputs("Harnessly Agent: started with the ad hoc LaunchAgent\n", stderr)
    }

    static func launchctl(_ arguments: [String]) throws -> (status: Int32, output: String) {
        let process = Process()
        let pipe = Pipe()
        process.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        process.arguments = arguments
        process.standardOutput = pipe
        process.standardError = pipe
        try process.run()
        let output = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        return (process.terminationStatus, String(decoding: output, as: UTF8.self))
    }

    private static func requireSuccess(_ arguments: [String]) throws {
        let result = try launchctl(arguments)
        guard result.status == 0 else {
            fputs("Harnessly Agent: launchctl \(arguments[0]) failed: \(result.output.prefix(400))\n", stderr)
            throw NSError(domain: "HarnesslyAgentLaunchctl", code: Int(result.status))
        }
    }
}
