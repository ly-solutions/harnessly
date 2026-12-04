import AppKit
import CoreGraphics
import Foundation
import Vision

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
              row[kCGWindowLayer as String] as? Int == 0,
              (row[kCGWindowAlpha as String] as? Double ?? 1) > 0 else { continue }
        let rect = CGRect(x: x, y: y, width: width, height: height)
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
        Thread.sleep(forTimeInterval: 0.05)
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

func allowLocalTestNetwork() throws {
    let systemDialog = "com.apple.UserNotificationCenter"
    guard let owner = NSWorkspace.shared.frontmostApplication,
          owner.bundleIdentifier == systemDialog else { return }
    let capture = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".png")
    defer { try? FileManager.default.removeItem(at: capture) }
    let screenshot = Process()
    screenshot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
    screenshot.arguments = ["-x", "-D", "1", capture.path]
    try screenshot.run()
    screenshot.waitUntilExit()
    guard screenshot.terminationStatus == 0 else { fail("Could not capture the local network dialog") }

    let request = VNRecognizeTextRequest()
    request.recognitionLanguages = ["en-US"]
    try VNImageRequestHandler(url: capture, options: [:]).perform([request])
    let lines = (request.results ?? []).compactMap { observation in
        observation.topCandidates(1).first.map { (text: $0.string, box: observation.boundingBox) }
    }
    let message = lines.map { $0.text }.joined(separator: " ").lowercased()
    guard message.contains("harnessly"), message.contains("to find"), message.contains("devices on local networks"),
          lines.contains(where: { $0.text == "Don’t Allow" || $0.text == "Don't Allow" }),
          let button = lines.first(where: { $0.text == "Allow" }),
          NSWorkspace.shared.frontmostApplication?.processIdentifier == owner.processIdentifier else {
        fail("A different system dialog is in front of the Harnessly window")
    }
    let screen = CGDisplayBounds(CGMainDisplayID())
    click(CGPoint(x: screen.minX + screen.width * button.box.midX,
                  y: screen.minY + screen.height * (1 - button.box.midY)))
    let deadline = Date().addingTimeInterval(6)
    while NSWorkspace.shared.frontmostApplication?.bundleIdentifier == systemDialog && Date() < deadline {
        Thread.sleep(forTimeInterval: 0.05)
    }
    guard NSWorkspace.shared.frontmostApplication?.bundleIdentifier != systemDialog else {
        fail("The local network dialog did not close after clicking Allow")
    }
    print("Allowed the confirmed Harnessly local network prompt on the test runner")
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
try allowLocalTestNetwork()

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
        _ = covering.hide()
    }
}

point = point ?? findTitleBar(of: pid, for: 8)
guard let point else {
    let rows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
        as? [[String: Any]] ?? []
    for row in rows.prefix(12) {
        let owner = row[kCGWindowOwnerName as String] ?? "unknown"
        let layer = row[kCGWindowLayer as String] ?? "unknown"
        let bounds = row[kCGWindowBounds as String] ?? "unknown"
        print("Onscreen window: owner=\(owner) layer=\(layer) bounds=\(bounds)")
    }
    fail("Harnessly has no exposed title bar to click; foreground: \(foreground())")
}
click(point)
print("Posted a native click to the visible Harnessly window")
