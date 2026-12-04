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

func onscreenWindows() -> [[String: Any]] {
    CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
        as? [[String: Any]] ?? []
}

func bounds(of window: [String: Any]) -> CGRect? {
    guard let bounds = window[kCGWindowBounds as String] as? [String: Double],
          let x = bounds["X"], let y = bounds["Y"],
          let width = bounds["Width"], let height = bounds["Height"] else { return nil }
    return CGRect(x: x, y: y, width: width, height: height)
}

func exposedTitleBar(of pid: Int) -> CGPoint? {
    var above: [CGRect] = []
    let screen = CGDisplayBounds(CGMainDisplayID())
    for row in onscreenWindows() {
        guard let rect = bounds(of: row),
              row[kCGWindowLayer as String] as? Int == 0,
              (row[kCGWindowAlpha as String] as? Double ?? 1) > 0 else { continue }
        if row[kCGWindowOwnerPID as String] as? Int == pid,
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
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    } while Date() < until
    return nil
}

func click(_ point: CGPoint) {
    guard let down = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left),
          let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) else {
        fail("CoreGraphics could not create the native mouse click")
    }
    down.post(tap: .cghidEventTap)
    Thread.sleep(forTimeInterval: 0.04)
    up.post(tap: .cghidEventTap)
}

func hideFrontmostTestBrowser(_ browser: NSRunningApplication) {
    guard NSWorkspace.shared.frontmostApplication?.processIdentifier == browser.processIdentifier,
          let down = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(4), keyDown: true),
          let up = CGEvent(keyboardEventSource: nil, virtualKey: CGKeyCode(4), keyDown: false) else { return }
    down.flags = .maskCommand
    up.flags = .maskCommand
    down.post(tap: .cghidEventTap)
    up.post(tap: .cghidEventTap)
}

guard CommandLine.arguments.count == 2, let pid = Int(CommandLine.arguments[1]), pid > 1,
      let processIdentifier = pid_t(exactly: pid),
      let application = NSRunningApplication(processIdentifier: processIdentifier),
      application.bundleIdentifier == "ru.harnessly.desktop" else {
    fail("Expected the running signed Harnessly process")
}
print("Foreground before returning by mouse: \(foreground()); target PID \(pid)")
guard CGPreflightPostEventAccess() else {
    fail("The runner has no permission to post a native mouse event")
}

var point = findTitleBar(of: pid, for: 1)
if point == nil,
   let covering = NSWorkspace.shared.frontmostApplication,
   covering.processIdentifier != processIdentifier {
    let systemBrowser = ["com.apple.Safari", "com.google.Chrome", "org.chromium.Chromium",
                         "org.mozilla.firefox", "com.microsoft.edgemac"].contains(covering.bundleIdentifier ?? "")
    let otherInstance = covering.bundleIdentifier == application.bundleIdentifier
        && covering.bundleURL == application.bundleURL
    if systemBrowser || otherInstance {
        // Move only the known browser or another copy of this CI app aside.
        print("Moving the covering window aside: \(foreground())")
        if systemBrowser {
            hideFrontmostTestBrowser(covering)
        } else {
            _ = covering.hide()
        }
    }
}

point = point ?? findTitleBar(of: pid, for: 8)
guard let point else {
    for row in onscreenWindows().prefix(12) {
        let owner = row[kCGWindowOwnerName as String] ?? "unknown"
        let layer = row[kCGWindowLayer as String] ?? "unknown"
        let bounds = row[kCGWindowBounds as String] ?? "unknown"
        print("Onscreen window: owner=\(owner) layer=\(layer) bounds=\(bounds)")
    }
    fail("Harnessly has no exposed title bar to click; foreground: \(foreground())")
}
click(point)
print("Posted a native click to the visible Harnessly window")
