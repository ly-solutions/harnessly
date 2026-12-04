import AppKit

@MainActor
final class AgentNotchBridge {
    private let notch: AgentNotch
    private var feed = NotchFeed()
    private var snapshot = NotchSnapshot()
    private var cursors: [ComputerCursorState] = []
    private var observer: NSObjectProtocol?

    init(stopComputerUse: @escaping () -> Void, updateAction: @escaping (NotchUpdateAction, String) -> Void) {
        notch = AgentNotch(
            stopComputerUse: stopComputerUse, updateAction: updateAction,
            answer: sendNotchAnswer,
            desktopDecision: { request, decision, completion in
                switch request.kind {
                case .enableMac:
                    decideDesktopRequest(
                        workspaceId: request.id.workspace, requestId: request.id.request,
                        decision: decision.rawValue, completion: completion
                    )
                case .permission(_, let device, _, _):
                    decideNotchPermission(request.id, device: device, decision: decision, completion: completion)
                }
            },
            attach: attachNotchFile
        )
    }

    func setDesktopUpdate(_ update: NotchUpdate?) {
        guard snapshot.update != update else { return }
        snapshot.update = update
        notch.update(snapshot, announce: false)
    }

    var isEnabled: Bool { notch.isEnabled }
    func toggle() { notch.setEnabled(!isEnabled) }
    func toggleFromKeyboard() { notch.toggleFromKeyboard() }

    func install() {
        guard observer == nil else { return }
        DispatchQueue.global(qos: .utility).async { NotchDropFiles.prune() }
        if let json = hl_agent_spaces() {
            defer { hl_agent_free(json) }
            receive(Data(String(cString: json).utf8))
        }
        observer = NotificationCenter.default.addObserver(
            forName: Notification.Name("HarnesslyAgentStateChanged"), object: nil, queue: .main
        ) { [weak self] notification in
            guard let data = notification.userInfo?["snapshot"] as? Data else { return }
            MainActor.assumeIsolated { self?.receive(data) }
        }
        let computer = ComputerUse.shared
        computer.cursorStateDidChange = { [weak self] cursors in self?.updateCursors(cursors) }
        updateCursors(computer.cursorState)
    }

    deinit {
        if let observer { NotificationCenter.default.removeObserver(observer) }
    }

    private func receive(_ data: Data) {
        guard var next = feed.decode(data) else { return }
        next.computerUse = snapshot.computerUse
        next.update = snapshot.update
        snapshot = next
        notch.update(next)
    }

    private func updateCursors(_ next: [ComputerCursorState]) {
        let equal = next.count == cursors.count && zip(next, cursors).allSatisfy { cursor, previous in
            cursor.workspaceID == previous.workspaceID && cursor.conversationID == previous.conversationID
                && cursor.label == previous.label && cursor.app == previous.app && cursor.color == previous.color
                && cursor.activity == previous.activity
        }
        guard !equal else { return }
        cursors = next
        snapshot.computerUse = next.map { cursor in
            let app = NotchApplicationInfo.resolve(cursor.app)
            return NotchComputerUse(
                id: .init(workspace: cursor.workspaceID, conversation: cursor.conversationID),
                label: cursor.label, application: app.name,
                color: cursor.color, icon: app.icon, activity: NotchComputerActivity(rawValue: cursor.activity.rawValue)
            )
        }
        notch.update(snapshot, announce: false)
    }
}
