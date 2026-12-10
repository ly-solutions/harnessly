import AppKit
import ApplicationServices
import Carbon.HIToolbox

private weak var currentMenu: AgentMenu?

private struct Spaces: Decodable {
    let paused: Bool
    let spaces: [Space]
    let localCLIs: [String]?
    let permissionRequests: [PermissionRequest]?
}

private struct PermissionRequest: Decodable {
    struct Agent: Decodable {
        let machineId: String
        let conversationId: String
    }
    let requestId: String
    let workspaceId: String
    let kind: String
    let target: String
    let reason: String
    let agent: Agent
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
    let linkState: String?
    let linkError: String?
    let paired: Bool
    let runtime: Bool?
    let tools: Bool?
    let grants: Grants
    let chats: [DesktopChatState]?
    let feedReady: Bool?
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
    private lazy var notch = AgentNotchBridge(
        stopComputerUse: { [weak self] in self?.stop() },
        updateAction: sendUpdateAction
    )
    private let sendUpdateAction: (NotchUpdateAction, String) -> Void
    private let auditURL: URL
    private let interruptBrowser: () -> Void
    private var hotKey: EventHotKeyRef?
    private var notchKey: EventHotKeyRef?
    private var hotKeyHandler: EventHandlerRef?
    private var notchShortcut = NotchShortcut.standard
    private let notchShortcutKey = "AgentNotchShortcut"
    private var notchKeyPressed = false
    private var requestingPermission = false
    private var pendingPermission: [String: Any]?
    private var reportedSnapshot = Data()
    private var feedRefreshScheduled = false
    private let notifications = DesktopNotifications()
    private var knownSpaces = Set<String>()

    init(
        auditURL: URL, interruptBrowser: @escaping () -> Void,
        sendUpdateAction: @escaping (NotchUpdateAction, String) -> Void
    ) {
        self.auditURL = auditURL
        self.interruptBrowser = interruptBrowser
        self.sendUpdateAction = sendUpdateAction
        super.init()
    }

    static func setDesktopUpdate(_ update: NotchUpdate?) {
        currentMenu?.notch.setDesktopUpdate(update)
    }

    func install() {
        currentMenu = self
        menu.delegate = self
        item.menu = menu
        notifications.install()
        notch.install()
        updateIndicator()
        registerHotKeys()
        ComputerUse.shared.observeSession()
    }

    private func registerHotKeys() {
        let types = [
            EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed)),
            EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyReleased))
        ]
        let target = GetApplicationEventTarget()
        let registered = types.withUnsafeBufferPointer { types in
            InstallEventHandler(target, { _, event, _ in
                guard let event else { return OSStatus(eventNotHandledErr) }
                var identifier = EventHotKeyID(signature: 0, id: 0)
                let result = GetEventParameter(
                    event, EventParamName(kEventParamDirectObject), EventParamType(typeEventHotKeyID), nil,
                    MemoryLayout<EventHotKeyID>.size, nil, &identifier
                )
                guard result == noErr, identifier.signature == 0x484C5354 else { return OSStatus(eventNotHandledErr) }
                let key = identifier.id
                guard key == 1 || key == 2 else { return OSStatus(eventNotHandledErr) }
                let pressed = GetEventKind(event) == UInt32(kEventHotKeyPressed)
                DispatchQueue.main.async { currentMenu?.handleHotKey(key, pressed: pressed) }
                return noErr
            }, types.count, types.baseAddress, nil, &hotKeyHandler)
        }
        guard registered == noErr else { return }
        let id = EventHotKeyID(signature: 0x484C5354, id: 1)
        let result = RegisterEventHotKey(UInt32(kVK_Escape), UInt32(cmdKey | shiftKey), id, target, 0, &hotKey)
        if result != noErr {
            hotKey = nil
        }
        if let data = UserDefaults.standard.data(forKey: notchShortcutKey),
           let previous = try? JSONDecoder().decode(NotchShortcut.self, from: data)
        {
            notchShortcut = previous
        }
        if notch.isEnabled { _ = registerNotchKey(notchShortcut) }
    }

    private func handleHotKey(_ key: UInt32, pressed: Bool) {
        if key == 1 {
            if pressed { stop() }
            return
        }
        guard notchKey != nil else { return }
        let toggle = pressed && !notchKeyPressed
        notchKeyPressed = pressed
        if toggle { notch.toggleFromKeyboard() }
    }

    private func registerNotchKey(_ shortcut: NotchShortcut) -> Bool {
        let identifier = EventHotKeyID(signature: 0x484C5354, id: 2)
        let status = RegisterEventHotKey(shortcut.keyCode, shortcut.modifiers, identifier,
                                         GetApplicationEventTarget(), 0, &notchKey)
        if status != noErr { notchKey = nil }
        return status == noErr
    }

    private func unregisterNotchKey() {
        if let notchKey { UnregisterEventHotKey(notchKey) }
        notchKey = nil
        notchKeyPressed = false
    }

    @objc private func configureNotchKey() {
        let alert = NSAlert()
        alert.messageText = "Сочетание клавиш чёлки"
        alert.informativeText = "Нажмите сочетание с ⌘, ⌥ или ⌃."
        alert.addButton(withTitle: "Сохранить")
        alert.addButton(withTitle: "Отмена")
        alert.addButton(withTitle: "По умолчанию")
        let recorder = NotchShortcutRecorder(notchShortcut)
        alert.accessoryView = recorder
        alert.window.initialFirstResponder = recorder
        alert.window.makeFirstResponder(recorder)
        NSApp.activate(ignoringOtherApps: true)
        let response = alert.runModal()
        guard response == .alertFirstButtonReturn || response == .alertThirdButtonReturn else { return }
        let next = response == .alertThirdButtonReturn ? NotchShortcut.standard : recorder.shortcut
        guard next != notchShortcut || notchKey == nil else { return }
        unregisterNotchKey()
        guard registerNotchKey(next) else {
            if notch.isEnabled { _ = registerNotchKey(notchShortcut) }
            let unavailable = NSAlert()
            unavailable.messageText = "Сочетание клавиш недоступно"
            unavailable.informativeText = "Выберите другое сочетание."
            unavailable.runModal()
            return
        }
        if !notch.isEnabled { unregisterNotchKey() }
        notchShortcut = next
        UserDefaults.standard.set(try? JSONEncoder().encode(next), forKey: notchShortcutKey)
    }

    private func snapshotData() -> Data? {
        guard let data = hl_agent_spaces() else { return nil }
        defer { hl_agent_free(data) }
        return Data(String(cString: data).utf8)
    }

    private func snapshot() -> Spaces? {
        guard let data = snapshotData() else { return nil }
        return try? JSONDecoder().decode(Spaces.self, from: data)
    }

    fileprivate func scheduleFeedRefresh() {
        guard !feedRefreshScheduled else { return }
        feedRefreshScheduled = true
        DispatchQueue.main.asyncAfter(deadline: .now() + .milliseconds(90)) { [weak self] in
            self?.feedRefreshScheduled = false
            self?.updateIndicator()
        }
    }

    private func updateIndicator() {
        guard let incoming = snapshotData(),
              let state = try? JSONDecoder().decode(Spaces.self, from: incoming) else { return }
        let online = state.spaces.contains(where: \.online)
        let unread = state.spaces.reduce(0) { count, space in
            count + (space.chats ?? []).filter(\.unread).count
        }
        item.button?.image = NSImage(systemSymbolName: state.paused ? "pause.circle" : (online ? "cursorarrow.rays" : "circle.dotted"),
                                    accessibilityDescription: "Harnessly Agent")
        item.button?.toolTip = state.paused ? "Harnessly Agent · на паузе" : (online ? "Harnessly Agent · на связи" : "Harnessly Agent · нет соединения")
        item.button?.title = unread > 0 ? String(min(unread, 99)) : ""
        item.length = unread > 0 ? NSStatusItem.variableLength : NSStatusItem.squareLength

        let nextSpaces = Set(state.spaces.map(\.id))
        for removed in knownSpaces.subtracting(nextSpaces) {
            notifications.removeWorkspace(removed)
        }
        knownSpaces = nextSpaces
        for space in state.spaces {
            notifications.update(workspace: space.id, chats: space.chats ?? [],
                                 ready: space.feedReady ?? false, online: space.online)
        }

        guard var payload = (try? JSONSerialization.jsonObject(with: incoming)) as? [String: Any] else { return }
        if let pendingPermission { payload["pendingPermission"] = pendingPermission }
        guard let next = try? JSONSerialization.data(withJSONObject: payload, options: [.sortedKeys]), next != reportedSnapshot else { return }
        reportedSnapshot = next
        NotificationCenter.default.post(name: Notification.Name("HarnesslyAgentStateChanged"), object: nil,
                                        userInfo: ["snapshot": next])
    }

    func menuNeedsUpdate(_ menu: NSMenu) {
        menu.removeAllItems()
        guard let state = snapshot() else { return }
        for space in state.spaces {
            let item = menu.addItem(withTitle: "\(space.origin) · \(space.id.prefix(8))", action: nil, keyEquivalent: "")
            let sub = NSMenu()
            sub.autoenablesItems = false
            item.submenu = sub
            let status: String
            if state.paused {
                status = "Локальный агент на паузе"
            } else if space.online {
                status = "На связи с хабом"
            } else if !space.paired {
                status = "Ожидает подключения"
            } else if space.linkState == "connecting" {
                status = "Подключение к хабу…"
            } else if space.linkState == "revoked" {
                status = "Отключено со стороны хаба"
            } else if let err = space.linkError, !err.isEmpty {
                status = "Нет связи с хабом: \(err)"
            } else {
                status = "Нет связи с хабом"
            }
            sub.addItem(withTitle: status, action: nil, keyEquivalent: "")
            if space.paired {
                let retry = sub.addItem(withTitle: "Переподключить", action: #selector(reconnectSpace(_:)), keyEquivalent: "")
                retry.target = self
                retry.representedObject = space.id
            }
            let notify = sub.addItem(withTitle: "Системные уведомления", action: #selector(toggleNotifications(_:)), keyEquivalent: "")
            notify.target = self
            notify.state = notifications.enabled(space.id) ? .on : .off
            notify.representedObject = space.id
            sub.addItem(.separator())
            for request in (state.permissionRequests ?? []).filter({ $0.workspaceId == space.id }) {
                let pending = sub.addItem(withTitle: request.reason, action: #selector(reviewPermission(_:)), keyEquivalent: "")
                pending.target = self
                pending.representedObject = request
            }
            let runningLocally = space.runtime ?? false
            let local = sub.addItem(withTitle: runningLocally ? "Остановить локальную машину" : "Запустить локальную машину",
                                    action: #selector(localRuntime(_:)), keyEquivalent: "")
            local.target = self
            local.isEnabled = space.paired && (runningLocally || !(state.localCLIs ?? []).isEmpty)
            local.representedObject = GrantAction(space: space, kind: "runtime", title: "Локальная машина", enabled: runningLocally)
            if space.paired && (state.localCLIs ?? []).isEmpty {
                sub.addItem(withTitle: "Установите Codex или Claude Code для локального режима", action: nil, keyEquivalent: "")
            }
            let remote = sub.addItem(withTitle: "Разрешить инструменты VM на этом Mac", action: #selector(remoteTools(_:)), keyEquivalent: "")
            remote.target = self
            remote.state = (space.tools ?? false) ? .on : .off
            remote.isEnabled = space.paired && !(space.grants.files ?? []).isEmpty
            remote.representedObject = GrantAction(space: space, kind: "tools", title: "Инструменты", enabled: space.tools ?? false)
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
        let shortcutTitle = notch.isEnabled && notchKey == nil ? "Сочетание клавиш чёлки…" : "Сочетание клавиш чёлки (\(notchShortcut.title))…"
        menu.addItem(withTitle: shortcutTitle, action: #selector(configureNotchKey), keyEquivalent: "").target = self
        menu.addItem(withTitle: "Открыть журнал", action: #selector(audit), keyEquivalent: "").target = self
    }

    @objc func stop() {
        pauseAndDisconnect(closeShield: true)
    }

    static func stopFromShield() {
        if let currentMenu {
            currentMenu.pauseAndDisconnect(closeShield: false)
        } else {
            hl_agent_pause(true)
        }
    }

    private func pauseAndDisconnect(closeShield: Bool) {
        hl_agent_pause(true)
        if closeShield { ComputerUse.shared.cancel() }
        interruptBrowser()
        updateIndicator()
    }

    @objc private func resume() {
        hl_agent_pause(false)
        updateIndicator()
    }

    @objc private func reconnectSpace(_ item: NSMenuItem) {
        guard let workspace = item.representedObject as? String else { return }
        _ = workspace.withCString { hl_agent_reconnect($0) }
        updateIndicator()
    }

    @objc private func audit() {
        NSWorkspace.shared.activateFileViewerSelecting([auditURL])
    }

    @objc private func toggleNotifications(_ item: NSMenuItem) {
        guard let workspace = item.representedObject as? String else { return }
        notifications.toggle(workspace) { [weak self] in self?.updateIndicator() }
    }

    @objc private func toggleNotch() {
        notch.toggle()
        if notch.isEnabled {
            _ = registerNotchKey(notchShortcut)
        } else {
            unregisterNotchKey()
        }
    }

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

    @objc private func remoteTools(_ item: NSMenuItem) {
        guard let action = item.representedObject as? GrantAction else { return }
        var folder = ""
        if !action.enabled {
            NSApp.activate(ignoringOtherApps: true)
            let panel = NSOpenPanel()
            panel.canChooseDirectories = true
            panel.canChooseFiles = false
            panel.prompt = "Разрешить"
            panel.message = "Выберите папку из доступа «Файлы». Чаты этого пространства смогут запускать в ней команды в песочнице."
            guard panel.runModal() == .OK, let url = panel.url else { return }
            folder = url.resolvingSymlinksInPath().path
        }
        let saved = action.id.withCString { workspace in
            folder.withCString { hl_agent_tools_mode(workspace, $0) }
        }
        if !saved {
            let alert = NSAlert()
            alert.messageText = "Папка не входит в доступ «Файлы»"
            alert.runModal()
        }
        updateIndicator()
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

    static func workspaceFolders(_ payload: [String: Any]) -> Data {
        guard payload["version"] as? Int == Int(HLAgentXPCVersion),
              let id = payload["workspaceId"] as? String,
              let menu = currentMenu, !menu.requestingPermission,
              let space = menu.snapshot()?.spaces.first(where: { $0.id == id })
        else { return refused("ui_unavailable", "Workspace or folder selection unavailable") }
        menu.confirmGrant(GrantAction(space: space, kind: "files", title: "Файлы", enabled: false))
        let reply = try! JSONSerialization.data(withJSONObject: [
            "version": HLAgentXPCVersion, "workspaceId": id, "action": "list",
        ])
        return agentAccess(String(decoding: reply, as: UTF8.self))
    }

    @objc private func reviewPermission(_ item: NSMenuItem) {
        guard !requestingPermission, let request = item.representedObject as? PermissionRequest else { return }
        requestingPermission = true
        defer { requestingPermission = false }
        let alert = NSAlert()
        alert.messageText = request.reason
        let agent = request.agent.machineId + " " + request.agent.conversationId
        alert.informativeText = [request.target, agent].joined(separator: "\n")
        alert.addButton(withTitle: "Разрешить")
        alert.addButton(withTitle: "Нет")
        NSApp.activate(ignoringOtherApps: true)
        let decision = alert.runModal() == .alertFirstButtonReturn ? "allow" : "deny"
        let bytes = try! JSONSerialization.data(withJSONObject: [
            "version": HLAgentXPCVersion, "workspaceId": request.workspaceId,
            "action": "decide", "requestId": request.requestId, "decision": decision,
        ])
        _ = agentAccess(String(decoding: bytes, as: UTF8.self))
        updateIndicator()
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
                "handlesChatNotifications": (current.feedReady ?? false) && menu.notifications.enabled(id),
            ],
        ])
    }

    @objc private func changeGrant(_ item: NSMenuItem) {
        guard let grant = item.representedObject as? GrantAction else { return }
        confirmGrant(grant)
    }

    private func confirmGrant(_ grant: GrantAction) {
        guard !requestingPermission else { return }
        requestingPermission = true
        if !grant.enabled {
            pendingPermission = ["workspaceId": grant.id, "kind": grant.kind == "computer" ? "computerUse" : grant.kind,
                                 "startedAt": Int64(Date().timeIntervalSince1970 * 1000)]
            updateIndicator()
        }
        defer {
            requestingPermission = false
            pendingPermission = nil
            updateIndicator()
        }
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

@_cdecl("hl_app_state_changed")
func agentStateChanged() {
    DispatchQueue.main.async { currentMenu?.scheduleFeedRefresh() }
}
