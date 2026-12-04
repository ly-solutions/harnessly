import AppKit

@MainActor
final class AgentNotchBridge {
    private let notch = AgentNotch()
    private var feed = NotchFeed()
    private var snapshot = NotchSnapshot()
    private var observer: NSObjectProtocol?

    var isEnabled: Bool { notch.isEnabled }
    func toggle() { notch.setEnabled(!isEnabled) }

    func install() {
        guard observer == nil else { return }
        observer = NotificationCenter.default.addObserver(
            forName: Notification.Name("HarnesslyAgentStateChanged"), object: nil, queue: .main
        ) { [weak self] notification in
            guard let data = notification.userInfo?["snapshot"] as? Data else { return }
            MainActor.assumeIsolated {
                guard let self, var next = self.feed.decode(data) else { return }
                next.computerUse = self.snapshot.computerUse
                self.snapshot = next
                self.notch.update(next)
            }
        }
        let computer = ComputerUse.shared
        computer.cursorStateDidChange = { [weak self] cursors in self?.update(cursors) }
        update(computer.cursorState)
    }

    deinit {
        if let observer { NotificationCenter.default.removeObserver(observer) }
    }

    private func update(_ cursors: [ComputerCursorState]) {
        let applications = NSWorkspace.shared.runningApplications
        snapshot.computerUse = cursors.map { cursor in
            NotchComputerUse(
                id: .init(workspace: cursor.workspaceID, conversation: cursor.conversationID),
                label: cursor.label, application: cursor.app, color: cursor.color,
                icon: applications.first(where: { $0.localizedName == cursor.app })?.icon
            )
        }
        notch.update(snapshot, announce: false)
    }
}
