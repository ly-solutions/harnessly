import AppKit
import ApplicationServices
import Carbon.HIToolbox

private weak var currentMenu: AgentMenu?

private struct Spaces: Decodable {
    let paused: Bool
    let spaces: [Space]
    let localCLIs: [String]?
}

private struct Space: Decodable {
    struct Grants: Decodable {
        let browser: Bool?
        let screen: Bool?
        let files: [String]?
    }
    let id: String
    let origin: String
    let online: Bool
    let paired: Bool
    let runtime: Bool?
    let grants: Grants
}

private final class GrantAction {
    let id: String
    let origin: String
    let kind: String
    let title: String
    let enabled: Bool

    init(space: Space, kind: String, title: String, enabled: Bool) {
        self.id = space.id
        self.origin = space.origin
        self.kind = kind
        self.title = title
        self.enabled = enabled
    }
}

@MainActor
final class AgentMenu: NSObject, NSMenuDelegate {
    private let item = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
    private let menu = NSMenu()
    private let notch = AgentNotchBridge()
    private let auditURL: URL
    private let interruptBrowser: () -> Void
    private var hotKey: EventHotKeyRef?
    private var hotKeyHandler: EventHandlerRef?
    private var refresh: Timer?
    private var requestingPermission = false

    init(auditURL: URL, interruptBrowser: @escaping () -> Void) {
        self.auditURL = auditURL
        self.interruptBrowser = interruptBrowser
        super.init()
    }

    func install() {
        currentMenu = self
        menu.delegate = self
        item.menu = menu
        notch.install()
        updateIndicator()
        registerStopKey()
        refresh = Timer.scheduledTimer(withTimeInterval: 3, repeats: true) { [weak self] _ in
            self?.updateIndicator()
        }
        ComputerUse.shared.observeSession()
    }

    private func registerStopKey() {
        var type = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
        let target = GetApplicationEventTarget()
        let registered = InstallEventHandler(target, { _, _, _ in
            DispatchQueue.main.async { currentMenu?.stop() }
            return noErr
        }, 1, &type, nil, &hotKeyHandler)
        guard registered == noErr else { return }
        let id = EventHotKeyID(signature: 0x484C5354, id: 1)
        let result = RegisterEventHotKey(UInt32(kVK_Escape), UInt32(cmdKey | shiftKey), id, target, 0, &hotKey)
        if result != noErr {
            hotKey = nil
        }
    }

    private func snapshot() -> Spaces? {
        guard let data = hl_agent_spaces() else { return nil }
        defer { hl_agent_free(data) }
        return try? JSONDecoder().decode(Spaces.self, from: Data(String(cString: data).utf8))
    }

    private func updateIndicator() {
        let state = snapshot()
        let online = state?.spaces.contains(where: \.online) ?? false
        let paused = state?.paused ?? true
        item.button?.image = NSImage(systemSymbolName: paused ? "pause.circle" : (online ? "cursorarrow.rays" : "circle.dotted"),
                                    accessibilityDescription: "Harnessly Agent")
        item.button?.toolTip = paused ? "Harnessly Agent · на паузе" : (online ? "Harnessly Agent · на связи" : "Harnessly Agent · нет соединения")
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        guard let state = snapshot() else { return }
        for space in state.spaces {
            let item = menu.addItem(withTitle: "\(space.origin) · \(space.id.prefix(8))", action: nil, keyEquivalent: "")
            let sub = NSMenu()
            sub.autoenablesItems = false
            item.submenu = sub
            let status = space.online ? "На связи" : (space.paired ? "Нет соединения" : "Ожидает подключения")
            sub.addItem(withTitle: status, action: nil, keyEquivalent: "")
            sub.addItem(.separator())
            let runningLocally = space.runtime ?? false
            let local = sub.addItem(withTitle: runningLocally ? "Остановить локальную машину" : "Запустить локальную машину",
                                    action: #selector(localRuntime(_:)), keyEquivalent: "")
            local.target = self
            local.isEnabled = space.paired && (runningLocally || !(state.localCLIs ?? []).isEmpty)
            local.representedObject = GrantAction(space: space, kind: "runtime", title: "Локальная машина", enabled: runningLocally)
            if space.paired && (state.localCLIs ?? []).isEmpty {
                sub.addItem(withTitle: "Установите Codex или Claude Code для локального режима", action: nil, keyEquivalent: "")
            }
            sub.addItem(.separator())
            for (kind, title, enabled) in [
                ("browser", "Браузер", space.grants.browser ?? false),
                ("computer", "Computer use", space.grants.screen ?? false),
                ("files", "Файлы", !(space.grants.files ?? []).isEmpty),
            ] {
                let action = sub.addItem(withTitle: title, action: #selector(changeGrant(_:)), keyEquivalent: "")
                action.target = self
                action.state = enabled ? .on : .off
                action.representedObject = GrantAction(space: space, kind: kind, title: title, enabled: enabled)
            }
        }
        menu.addItem(.separator())
        if state.paused {
            menu.addItem(withTitle: "Продолжить работу", action: #selector(resume), keyEquivalent: "").target = self
        } else {
            menu.addItem(withTitle: hotKey == nil ? "Остановить агент" : "Остановить агент (⌘⇧Esc)",
                         action: #selector(stop), keyEquivalent: "").target = self
        }
        let shield = menu.addItem(withTitle: "Закрыть экран во время computer use", action: #selector(toggleShield), keyEquivalent: "")
        shield.target = self
        shield.state = ComputerUse.shared.shieldEnabled ? .on : .off
        let toggle = menu.addItem(withTitle: "Умная чёлка", action: #selector(toggleNotch), keyEquivalent: "")
        toggle.target = self
        toggle.state = notch.isEnabled ? .on : .off
        menu.addItem(withTitle: "Открыть журнал", action: #selector(audit), keyEquivalent: "").target = self
    }

    @objc func stop() {
        hl_agent_pause(true)
        ComputerUse.shared.cancel()
        interruptBrowser()
        updateIndicator()
    }

    @objc private func resume() {
        hl_agent_pause(false)
        updateIndicator()
    }

    @objc private func audit() {
        NSWorkspace.shared.activateFileViewerSelecting([auditURL])
    }

    @objc private func toggleNotch() { notch.toggle() }

    @objc private func toggleShield() {
        if ComputerUse.shared.shieldEnabled {
            ComputerUse.shared.shieldEnabled = false
            ComputerUse.shared.cancel()
            return
        }
        let alert = NSAlert()
        alert.messageText = "Закрыть экран во время работы агента"
        alert.informativeText = "Экран останется под заглушкой, пока задача активна. Касание остановит агент и заблокирует Mac."
        alert.addButton(withTitle: "Включить")
        alert.addButton(withTitle: "Отмена")
        NSApp.activate(ignoringOtherApps: true)
        ComputerUse.shared.shieldEnabled = alert.runModal() == .alertFirstButtonReturn
    }

    @objc private func localRuntime(_ item: NSMenuItem) {
        guard let action = item.representedObject as? GrantAction else { return }
        var request: [String: Any] = ["id": action.id, "stop": action.enabled]
        if !action.enabled {
            NSApp.activate(ignoringOtherApps: true)
            let folder = NSOpenPanel()
            folder.canChooseDirectories = true
            folder.canChooseFiles = false
            folder.message = "Рабочая папка для локальных чатов пространства " + action.origin
            guard folder.runModal() == .OK, let url = folder.url else { return }
            let alert = NSAlert()
            alert.messageText = "Запустить локальную машину"
            alert.informativeText = "При первом запуске введите одноразовый код с экрана добавления машины на хабе. Песочница ограничивает запись рабочей папкой и выданными каталогами."
            let group = NSStackView()
            group.orientation = .vertical
            group.alignment = .leading
            let code = NSSecureTextField()
            code.placeholderString = "Одноразовый код"
            code.widthAnchor.constraint(greaterThanOrEqualToConstant: 280).isActive = true
            let sandbox = NSButton(checkboxWithTitle: "Включить песочницу", target: nil, action: nil)
            sandbox.state = .on
            group.addArrangedSubview(code)
            group.addArrangedSubview(sandbox)
            alert.accessoryView = group
            alert.addButton(withTitle: "Запустить")
            alert.addButton(withTitle: "Отмена")
            guard alert.runModal() == .alertFirstButtonReturn else { return }
            if sandbox.state != .on {
                let confirm = NSAlert()
                confirm.messageText = "Запустить без песочницы?"
                confirm.informativeText = "Команды локальных чатов получат обычный доступ вашей учётной записи macOS."
                confirm.addButton(withTitle: "Запустить без песочницы")
                confirm.addButton(withTitle: "Отмена")
                guard confirm.runModal() == .alertFirstButtonReturn else { return }
            }
            request["settings"] = ["folder": url.resolvingSymlinksInPath().path, "sandbox": sandbox.state == .on]
            request["code"] = code.stringValue
            code.stringValue = ""
        }
        let payload = try! JSONSerialization.data(withJSONObject: request)
        DispatchQueue.global(qos: .userInitiated).async {
            let input = String(decoding: payload, as: UTF8.self)
            guard let reply = input.withCString(hl_agent_local_runtime) else { return }
            let response = Data(String(cString: reply).utf8)
            hl_agent_free(reply)
            let result = (try? JSONSerialization.jsonObject(with: response)) as? [String: Any]
            let failure = result?["error"] as? String
            DispatchQueue.main.async {
                if let failure {
                    let alert = NSAlert()
                    alert.messageText = "Локальная машина недоступна"
                    alert.informativeText = failure
                    NSApp.activate(ignoringOtherApps: true)
                    alert.runModal()
                }
                self.updateIndicator()
            }
        }
    }

    static func workspacePermissions(_ data: Data, prompt: Bool) -> Data {
        guard data.count <= 4096,
              let payload = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let version = payload["version"] as? Int, version == Int(HLAgentXPCVersion),
              let id = payload["workspaceId"] as? String, UUID(uuidString: id) != nil,
              let menu = currentMenu, let space = menu.snapshot()?.spaces.first(where: { $0.id == id })
        else { return refused("invalid_request", "Unknown workspace or invalid permission request") }

        if prompt {
            guard !menu.requestingPermission else { return refused("ui_unavailable", "Another permission window is open") }
            let kind: String
            let title: String
            let granted: Bool
            switch payload["kind"] as? String {
            case "files":
                kind = "files"
                title = "Файлы"
                granted = !(space.grants.files ?? []).isEmpty
            case "computerUse":
                kind = "computer"
                title = "Computer use"
                granted = space.grants.screen ?? false
            case "browser":
                kind = "browser"
                title = "Браузер"
                granted = space.grants.browser ?? false
            default:
                return refused("invalid_request", "Unknown permission type")
            }
            if !granted {
                menu.confirmGrant(GrantAction(space: space, kind: kind, title: title, enabled: false))
            } else if kind == "computer" && (!CGPreflightScreenCaptureAccess() || !AXIsProcessTrusted()) {
                menu.requestingPermission = true
                defer { menu.requestingPermission = false }
                NSApp.activate(ignoringOtherApps: true)
                menu.requestSystemPermissions()
            }
        }
        guard let current = menu.snapshot()?.spaces.first(where: { $0.id == id })
        else { return refused("target_closed", "This workspace was removed") }
        return try! JSONSerialization.data(withJSONObject: [
            "version": HLAgentXPCVersion,
            "result": [
                "files": !(current.grants.files ?? []).isEmpty,
                "computerUse": (current.grants.screen ?? false) && CGPreflightScreenCaptureAccess() && AXIsProcessTrusted(),
                "browser": current.grants.browser ?? false,
            ],
        ])
    }

    private func requestSystemPermissions() {
        _ = CGRequestScreenCaptureAccess()
        let options = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true]
        _ = AXIsProcessTrustedWithOptions(options as CFDictionary)
    }

    @objc private func changeGrant(_ item: NSMenuItem) {
        guard let grant = item.representedObject as? GrantAction else { return }
        confirmGrant(grant)
    }

    private func confirmGrant(_ grant: GrantAction) {
        guard !requestingPermission else { return }
        requestingPermission = true
        defer { requestingPermission = false }
        var directories: [String] = []
        if !grant.enabled {
            NSApp.activate(ignoringOtherApps: true)
            if grant.kind == "files" {
                let panel = NSOpenPanel()
                panel.canChooseDirectories = true
                panel.canChooseFiles = false
                panel.allowsMultipleSelection = true
                panel.message = "Папки для чтения и записи в пространстве \(grant.origin)"
                guard panel.runModal() == .OK else { return }
                directories = panel.urls.map { $0.resolvingSymlinksInPath().path }
            } else {
                let alert = NSAlert()
                alert.messageText = "Разрешить \(grant.title) для \(grant.origin)?"
                alert.informativeText = grant.kind == "browser"
                    ? "Агент сможет читать вкладку браузера панели и управлять ею."
                    : "Агент сможет читать окна приложений и управлять вводом."
                alert.addButton(withTitle: "Разрешить")
                alert.addButton(withTitle: "Отмена")
                guard alert.runModal() == .alertFirstButtonReturn else { return }
                if grant.kind == "computer" {
                    requestSystemPermissions()
                }
            }
        }
        let payload = ["id": grant.id, "kind": grant.kind, "enabled": !grant.enabled, "folders": directories] as [String: Any]
        let bytes = try! JSONSerialization.data(withJSONObject: payload)
        if !String(decoding: bytes, as: UTF8.self).withCString(hl_agent_grant) {
            let alert = NSAlert()
            alert.messageText = "Не удалось сохранить доступ"
            alert.runModal()
        } else if grant.enabled {
            if grant.kind == "browser" { interruptBrowser() }
            if grant.kind == "computer" { ComputerUse.shared.cancel() }
        }
        updateIndicator()
    }
}
