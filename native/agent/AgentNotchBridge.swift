import AppKit

@MainActor
final class AgentNotchBridge {
    private let notch = AgentNotch()
    private var feed = NotchFeed()
    private var observer: NSObjectProtocol?

    var isEnabled: Bool { notch.isEnabled }
    func toggle() { notch.setEnabled(!isEnabled) }

    func install() {
        guard observer == nil else { return }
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
    }

    deinit {
        if let observer { NotificationCenter.default.removeObserver(observer) }
    }

    private func receive(_ data: Data) {
        guard let next = feed.decode(data) else { return }
        notch.update(next)
    }
}
