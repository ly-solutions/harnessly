import AppKit

@MainActor
final class ComputerApproval: NSObject, NSWindowDelegate {
    private let panel: NSPanel
    private(set) var decision: Bool?

    init(app: String, session: String, foreground: Bool, important: Bool) {
        panel = NSPanel(contentRect: CGRect(x: 0, y: 0, width: 410, height: 170),
                        styleMask: [.titled, .closable], backing: .buffered, defer: false)
        super.init()
        panel.title = "Harnessly · Computer use"
        panel.sharingType = .none
        panel.isReleasedWhenClosed = false
        panel.delegate = self

        let title = NSTextField(labelWithString: important ? "Разрешить важное действие?" : "Передать экран агенту?")
        title.font = .systemFont(ofSize: 17, weight: .semibold)
        let detail = foreground
            ? "Агент переключит Mac на \(app) и выполнит один шаг."
            : "Агент выполнит одно действие в \(app)."
        let summary = NSTextField(wrappingLabelWithString: "\(detail)\nСеанс \(session)")
        summary.maximumNumberOfLines = 4
        let cancel = NSButton(title: "Отмена", target: self, action: #selector(deny))
        cancel.keyEquivalent = "\u{1B}"
        let allow = NSButton(title: "Разрешить один шаг", target: self, action: #selector(accept))
        let buttons = NSStackView(views: [cancel, allow])
        buttons.spacing = 8
        let content = NSStackView(views: [title, summary, buttons])
        content.orientation = .vertical
        content.alignment = .leading
        content.spacing = 12
        content.translatesAutoresizingMaskIntoConstraints = false
        if let container = panel.contentView {
            container.addSubview(content)
            NSLayoutConstraint.activate([
                content.leadingAnchor.constraint(equalTo: container.leadingAnchor, constant: 20),
                content.trailingAnchor.constraint(equalTo: container.trailingAnchor, constant: -20),
                content.topAnchor.constraint(equalTo: container.topAnchor, constant: 18),
                summary.widthAnchor.constraint(equalTo: content.widthAnchor),
            ])
        }
    }

    func show() {
        panel.center()
        NSApp.activate(ignoringOtherApps: true)
        panel.makeKeyAndOrderFront(nil)
    }

    func close() {
        panel.orderOut(nil)
    }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        deny()
        return false
    }

    @objc private func accept() { decision = true }
    @objc private func deny() { decision = false }
}
