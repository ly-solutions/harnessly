import AppKit
import ScreenCaptureKit

@MainActor
private final class FixtureView: NSView {
    override func draw(_ dirtyRect: NSRect) {
        NSColor.systemBlue.setFill()
        NSBezierPath(rect: bounds).fill()
        NSColor.systemRed.setFill()
        NSBezierPath(rect: CGRect(x: 0, y: bounds.midY, width: bounds.midX, height: bounds.height / 2)).fill()
    }
}

@main
struct ComputerCaptureTests {
    @MainActor
    static func main() async throws {
        guard CGPreflightScreenCaptureAccess(), let screen = NSScreen.main else {
            print("SKIP overlay and Retina capture: no authorized screen capture on this runner")
            return
        }
        let application = NSApplication.shared
        application.setActivationPolicy(.accessory)
        application.finishLaunching()
        let rect = CGRect(x: screen.visibleFrame.midX - 100, y: screen.visibleFrame.midY - 80, width: 200, height: 160)
        let fixture = NSWindow(contentRect: rect, styleMask: .borderless, backing: .buffered, defer: false)
        fixture.contentView = FixtureView(frame: CGRect(origin: .zero, size: rect.size))
        fixture.title = "Computer use capture fixture"
        fixture.sharingType = .readOnly
        fixture.orderFrontRegardless()
        fixture.displayIfNeeded()
        defer { fixture.orderOut(nil) }

        try await Task.sleep(nanoseconds: 250_000_000)
        let windows = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: true).windows
        guard let window = windows.first(where: { $0.windowID == CGWindowID(fixture.windowNumber) }) else {
            throw ComputerRefusal("test_failed", "The fixture window is absent from ScreenCaptureKit")
        }
        let before = try await captureComputerWindow(window)
        let cursors = ComputerCursors()
        defer { cursors.clear() }
        let point = CGPoint(x: window.frame.minX + 30, y: window.frame.minY + 25)
        cursors.show(scope: "fixture", workspace: "workspace", conversation: "test", app: "fixture", at: point, clicked: true)
        precondition(cursors.state.count == 1, "The fixture cursor must be visible during capture")
        let after = try await captureComputerWindow(window)
        let beforePixels = NSBitmapImageRep(cgImage: before).representation(using: .png, properties: [:])
        let afterPixels = NSBitmapImageRep(cgImage: after).representation(using: .png, properties: [:])
        precondition(beforePixels != nil && beforePixels == afterPixels, "An agent cursor appeared in the window capture")
        print("PASS agent cursor is absent from the ScreenCaptureKit window capture")

        let crop = CGRect(x: 10, y: 10, width: 40, height: 20)
        let detail = try await captureComputerWindow(window, crop: crop)
        let expected = 40 * screen.backingScaleFactor
        precondition(abs(CGFloat(detail.width) - expected) <= 1, "Wrong pixel density for the logical crop")
        let bitmap = NSBitmapImageRep(cgImage: detail)
        let color = bitmap.colorAt(x: detail.width / 2, y: detail.height / 2)?.usingColorSpace(.deviceRGB)
        precondition(color.map { $0.redComponent > $0.blueComponent } == true, "The crop did not select the top-left red quadrant")
        print("PASS Retina pixel density and top-left crop coordinates")
    }
}
