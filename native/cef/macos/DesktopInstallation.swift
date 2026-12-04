import AppKit
import CoreServices
import Darwin
import ServiceManagement

enum DesktopInstallation {
    static let actionTitle = "Переместить в Программы и перезапустить"
    static let refusalCode = "agent_install_required"
    private static let serviceName = DesktopLegacyAgent.label + ".plist"

    @MainActor private static var installing = false
    private static let registrationQueue = DispatchQueue(label: "ru.harnessly.desktop.agent-registration")
    private enum Recovery: Equatable { case none, registeredAgain, legacy }
    // Both values belong to registrationQueue.
    private static var recovery: Recovery = .none
    private static var failedRepair = false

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

    private static func refreshApplicationRegistration(_ bundle: URL) {
        let bundle = bundle.resolvingSymlinksInPath().standardizedFileURL
        let status = LSRegisterURL(bundle as CFURL, true)
        if status != 0 {
            fputs("Harnessly app Launch Services registration failed (\(status))\n", stderr)
        } else {
            fputs("Harnessly app registered with Launch Services\n", stderr)
        }
    }

    static func startAgentService() {
        registrationQueue.async {
            guard DesktopLegacyAgent.hasVerifiedPeer() else {
                fputs("Harnessly Agent registration requires the signed executable in this app bundle\n", stderr)
                return
            }
            refreshApplicationRegistration(Bundle.main.bundleURL)
            do {
                if try DesktopLegacyAgent.reconcile(
                    adHoc: AgentXPCSigning.currentInstallIsAdHoc(),
                    activePlist: launchdAgentState()?.plistPath
                ) {
                    return
                }
            } catch {
                failedRepair = true
                let problem = error as NSError
                fputs("Harnessly Agent could not retire its ad hoc registration (\(problem.domain) \(problem.code))\n", stderr)
                return
            }
            let service = SMAppService.agent(plistName: serviceName)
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
            // Give a newly registered on-load service a chance to start before reading launchd.
            registrationQueue.asyncAfter(deadline: .now() + 1) {
                #if HARNESSLY_INSTALL_SMOKE
                let simulateConfigurationFailure = ProcessInfo.processInfo.environment["HARNESSLY_CEF_TEST_LEGACY_AGENT"] == "1"
                    && AgentXPCSigning.currentInstallIsAdHoc()
                _ = repairAgentRegistrationIfNeeded(simulateConfigurationFailure: simulateConfigurationFailure)
                #else
                _ = repairAgentRegistrationIfNeeded()
                #endif
            }
        }
    }

    // An XPC failure can expose a late launchd error after startup. Repairing the
    // registration never replays the operation whose connection was lost.
    static func repairAfterConnectionFailure(deadlineExpired: Bool) -> Bool {
        registrationQueue.sync { repairAgentRegistrationIfNeeded(checkForStall: deadlineExpired) }
    }

    private static func repairAgentRegistrationIfNeeded(
        checkForStall: Bool = false,
        simulateConfigurationFailure: Bool = false
    ) -> Bool {
        let job = launchdAgentState()
        if job?.running == true && !simulateConfigurationFailure {
            failedRepair = false
            return false
        }
        if failedRepair { return true }
        let configurationFailed = job?.configurationFailed == true || simulateConfigurationFailure
        guard configurationFailed || checkForStall else { return false }
        let service = SMAppService.agent(plistName: serviceName)
        guard service.status == .enabled else { return configurationFailed }
        let useLegacy = configurationFailed && DesktopLegacyAgent.canActivate()
        guard recovery == .none || (useLegacy && recovery == .registeredAgain) else { return true }
        recovery = useLegacy ? .legacy : .registeredAgain
        let reason: String
        if simulateConfigurationFailure {
            reason = "simulated EX_CONFIG in macOS smoke"
        } else {
            reason = configurationFailed ? "EX_CONFIG" : "XPC deadline expired without a launchd PID"
        }
        fputs("Harnessly Agent: repairing launchd registration after \(reason)\n", stderr)
        do {
            refreshApplicationRegistration(Bundle.main.bundleURL)
            try service.unregister()
            if useLegacy {
                do {
                    try DesktopLegacyAgent.activate()
                    return false
                } catch {
                    // The modern job was already enabled before the fallback.
                    try? service.register()
                    throw error
                }
            }
            try service.register()
            failedRepair = service.status != .enabled
            fputs("Harnessly Agent registration status after repair: \(service.status.rawValue)\n", stderr)
        } catch {
            failedRepair = true
            let problem = error as NSError
            fputs("Harnessly Agent registration repair failed (\(problem.domain) \(problem.code))\n", stderr)
        }
        return failedRepair
    }

    private static func launchdAgentState() -> (running: Bool, configurationFailed: Bool, plistPath: String?)? {
        let job = "\(DesktopLegacyAgent.domain)/\(DesktopLegacyAgent.label)"
        guard let result = try? DesktopLegacyAgent.launchctl(["print", job]), result.status == 0 else { return nil }
        let lines = result.output.split(separator: "\n").map {
            $0.trimmingCharacters(in: .whitespaces)
        }
        let running = lines.contains { $0.range(of: #"^pid = [1-9][0-9]*$"#, options: .regularExpression) != nil }
        let configurationFailed = lines.contains {
            $0.range(of: #"^last exit code = 78(?:\s*:|$)"#, options: .regularExpression) != nil
        }
        let plistPath = lines.first { $0.hasPrefix("path = /") }.map { String($0.dropFirst("path = ".count)) }
        return (running, configurationFailed, plistPath)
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
                    try registrationQueue.sync {
                        _ = try DesktopLegacyAgent.reconcile(adHoc: false, activePlist: launchdAgentState()?.plistPath)
                        let service = SMAppService.agent(plistName: serviceName)
                        if service.status == .enabled { try service.unregister() }
                    }
                }
                refreshApplicationRegistration(destination)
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
