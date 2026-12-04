import AppKit
import CoreGraphics
import Foundation

func fail(_ message: String) -> Never {
    FileHandle.standardError.write(Data("\(message)\n".utf8))
    exit(1)
}

func foreground() -> String {
    guard let app = NSWorkspace.shared.frontmostApplication else { return "none" }
    return "\(app.bundleIdentifier ?? "unknown") (pid \(app.processIdentifier))"
}

func exposedTitleBar(of pid: Int) -> CGPoint? {
    let rows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
        as? [[String: Any]] ?? []
    var above: [CGRect] = []
    let screen = CGDisplayBounds(CGMainDisplayID())
    for row in rows {
        guard let bounds = row[kCGWindowBounds as String] as? [String: Double],
              let x = bounds["X"], let y = bounds["Y"],
              let width = bounds["Width"], let height = bounds["Height"],
              (row[kCGWindowAlpha as String] as? Double ?? 1) > 0 else { continue }
        let rect = CGRect(x: x, y: y, width: width, height: height)
        if row[kCGWindowOwnerPID as String] as? Int == pid,
           row[kCGWindowLayer as String] as? Int == 0,
           rect.width >= 300, rect.height >= 160 {
            for fraction in [CGFloat(0.5), 0.3, 0.7] {
                let point = CGPoint(x: rect.minX + rect.width * fraction, y: rect.minY + 15)
                if screen.contains(point) && !above.contains(where: { $0.contains(point) }) {
                    return point
                }
            }
        }
        above.append(rect)
    }
    return nil
}

func findTitleBar(of pid: Int, for seconds: TimeInterval) -> CGPoint? {
    let until = Date().addingTimeInterval(seconds)
    repeat {
        if let point = exposedTitleBar(of: pid) { return point }
        Thread.sleep(forTimeInterval: 0.05)
    } while Date() < until
    return nil
}

guard CommandLine.arguments.count == 2, let pid = Int(CommandLine.arguments[1]), pid > 1,
      let processIdentifier = pid_t(exactly: pid),
      let application = NSRunningApplication(processIdentifier: processIdentifier),
      application.bundleIdentifier == "ru.harnessly.desktop" else {
    fail("Expected the running signed Harnessly process")
}
print("Foreground after the browser-return link: \(foreground())")
guard CGPreflightPostEventAccess() else {
    fail("The runner has no permission to post a native mouse event")
}

var point = findTitleBar(of: pid, for: 1)
if point == nil,
   let browser = NSWorkspace.shared.frontmostApplication,
   let identifier = browser.bundleIdentifier,
   ["com.apple.Safari", "com.google.Chrome", "org.chromium.Chromium", "org.mozilla.firefox", "com.microsoft.edgemac"].contains(identifier) {
    // As when the person moves their browser aside before clicking the picker.
    print("Moving the system browser aside: \(identifier)")
    _ = browser.hide()
    point = findTitleBar(of: pid, for: 4)
}

guard let point else { fail("Harnessly has no exposed title bar to click; foreground: \(foreground())") }
guard let down = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left),
      let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) else {
    fail("CoreGraphics could not create the native mouse click")
}
down.post(tap: .cghidEventTap)
Thread.sleep(forTimeInterval: 0.04)
up.post(tap: .cghidEventTap)
print("Posted a native click to the visible Harnessly window")
