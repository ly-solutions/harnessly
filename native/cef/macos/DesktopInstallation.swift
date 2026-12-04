import AppKit
import Darwin
import ServiceManagement

enum DesktopInstallation {
    static let actionTitle = "Переместить в Программы и перезапустить"
    static let refusalCode = "agent_install_required"
    static let serviceName = "ru.harnessly.desktop.agent.plist"

    @MainActor private static var installing = false

    static func needsMove(_ bundle: URL = Bundle.main.bundleURL) -> Bool {
        let path = bundle.resolvingSymlinksInPath().standardizedFileURL
        guard !path.pathComponents.contains("AppTranslocation") else { return true }
        let homeApps = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent("Applications", isDirectory: true)
        let systemApps = URL(fileURLWithPath: "/Applications", isDirectory: true)
        return ![systemApps, homeApps].contains {
            let pathToApps = $0.resolvingSymlinksInPath().standardizedFileURL.path
            return path.path.hasPrefix(pathToApps + "/")
        }
    }

    static func launchdConfigurationFailed() -> Bool {
        let process = Process()
        let pipe = Pipe()
        process.executableURL = URL(fileURLWithPath: "/bin/launchctl")
        process.arguments = ["print", "gui/\(getuid())/ru.harnessly.desktop.agent"]
        process.standardOutput = pipe
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
        } catch {
            return false
        }
        let output = pipe.fileHandleForReading.readDataToEndOfFile()
        process.waitUntilExit()
        guard process.terminationStatus == 0 else { return false }
        return String(decoding: output, as: UTF8.self).split(separator: "\n").contains {
            $0.trimmingCharacters(in: .whitespaces)
                .range(of: #"^last exit code = 78(?:\s*:|$)"#, options: .regularExpression) != nil
        }
    }

    @MainActor
    static func showPrompt() {
        let alert = NSAlert()
        alert.messageText = "Переместите Harnessly в Программы"
        alert.informativeText = "Установите приложение в «Программы», чтобы macOS могла запускать Harnessly Agent."
        alert.addButton(withTitle: actionTitle)
        alert.addButton(withTitle: "Позже")
        #if HARNESSLY_INSTALL_SMOKE
        if let path = ProcessInfo.processInfo.environment["HARNESSLY_CEF_INSTALL_SMOKE"] {
            let timer = Timer(timeInterval: 0.1, repeats: false) { _ in
                MainActor.assumeIsolated {
                    if NSApplication.shared.modalWindow === alert.window,
                       let data = try? JSONSerialization.data(withJSONObject: [
                           "prompt": alert.messageText, "buttons": alert.buttons.map(\.title),
                       ]) {
                        try? data.write(to: URL(fileURLWithPath: path), options: .atomic)
                    }
                    NSApplication.shared.stopModal(withCode: .alertSecondButtonReturn)
                }
            }
            RunLoop.main.add(timer, forMode: .modalPanel)
            _ = alert.runModal()
            hl_cef_exit_to_install()
            return
        }
        #endif
        if alert.runModal() == .alertFirstButtonReturn { installAndRestart() }
    }

    @MainActor
    static func installAndRestart() {
        guard !installing else { return }
        installing = true
        let source = Bundle.main.bundleURL
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                let destination: URL
                if needsMove(source) {
                    destination = try copyToApplications(source)
                } else {
                    destination = source
                    let service = SMAppService.agent(plistName: serviceName)
                    if service.status == .enabled { try service.unregister() }
                }
                try relaunchAfterExit(destination)
                DispatchQueue.main.async { hl_cef_exit_to_install() }
            } catch {
                DispatchQueue.main.async {
                    installing = false
                    let alert = NSAlert()
                    alert.messageText = "Не удалось перезапустить Harnessly"
                    alert.informativeText = error.localizedDescription
                    alert.runModal()
                }
            }
        }
    }

    private static func copyToApplications(_ source: URL) throws -> URL {
        let files = FileManager.default
        let systemApps = URL(fileURLWithPath: "/Applications", isDirectory: true)
        let homeApps = files.homeDirectoryForCurrentUser.appendingPathComponent("Applications", isDirectory: true)
        let applications = files.isWritableFile(atPath: systemApps.path) ? systemApps : homeApps
        try files.createDirectory(at: applications, withIntermediateDirectories: true)
        let destination = applications.appendingPathComponent(source.lastPathComponent, isDirectory: true)
        if files.fileExists(atPath: destination.path) {
            guard !needsMove(destination), AgentXPCSigning.exactCopy(of: source, at: destination) else {
                throw NSError(domain: "HarnesslyInstallation", code: 1, userInfo: [
                    NSLocalizedDescriptionKey: "В «Программах» уже есть другая версия Harnessly. Откройте её или освободите место для новой версии.",
                ])
            }
            return destination
        }
        let staged = applications.appendingPathComponent(".Harnessly-\(UUID().uuidString).app", isDirectory: true)
        defer { try? files.removeItem(at: staged) }
        try files.copyItem(at: source, to: staged)
        guard AgentXPCSigning.exactCopy(of: source, at: staged) else {
            throw NSError(domain: "HarnesslyInstallation", code: 2, userInfo: [
                NSLocalizedDescriptionKey: "Не удалось проверить подпись скопированного приложения.",
            ])
        }
        try files.moveItem(at: staged, to: destination)
        return destination
    }

    private static func relaunchAfterExit(_ destination: URL) throws {
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/bin/sh")
        // The existing process owns the workspace lock. Pass the validated bundle path as a shell argument.
        process.arguments = ["-c", """
            remaining=120
            while [ "$remaining" -gt 0 ]; do
                if ! /bin/kill -0 "$1" 2>/dev/null; then
                    exec /usr/bin/open -n "$2"
                fi
                /bin/sleep 0.25
                remaining=$((remaining - 1))
            done
            """, "harnessly-relaunch", String(getpid()), destination.path]
        try process.run()
    }
}

@_cdecl("hl_cef_install_app")
func installDesktopApp() {
    DispatchQueue.main.async { DesktopInstallation.installAndRestart() }
}
