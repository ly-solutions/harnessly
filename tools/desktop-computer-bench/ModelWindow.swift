import AppKit

@MainActor
private final class Canvas: NSView {
    override var isFlipped: Bool { true }

    override func draw(_ dirtyRect: NSRect) {
        NSColor(calibratedWhite: 0.97, alpha: 1).setFill()
        NSBezierPath(rect: bounds).fill()
        NSColor(calibratedRed: 0.20, green: 0.25, blue: 0.65, alpha: 1).setFill()
        NSBezierPath(roundedRect: CGRect(x: 181, y: 125, width: 144, height: 47), xRadius: 9, yRadius: 9).fill()
        NSAttributedString(string: "Pointer sample", attributes: [
            .font: NSFont.systemFont(ofSize: 19, weight: .semibold),
            .foregroundColor: NSColor.white,
        ]).draw(at: CGPoint(x: 189, y: 136))
    }
}

@main
struct ModelWindow {
    @MainActor
    static func main() {
        let app = NSApplication.shared
        app.setActivationPolicy(.regular)
        app.finishLaunching()
        let window = NSWindow(contentRect: CGRect(x: 40, y: 60, width: 800, height: 450),
                              styleMask: .borderless, backing: .buffered, defer: false)
        window.title = "Grounding Fixture"
        window.contentView = Canvas(frame: CGRect(x: 0, y: 0, width: 800, height: 450))
        window.orderFrontRegardless()
        window.displayIfNeeded()
        app.activate(ignoringOtherApps: true)
        withExtendedLifetime(window) { app.run() }
    }
}
