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

func captureDisplay(to url: URL) throws {
    let screenshot = Process()
    screenshot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
    screenshot.arguments = ["-x", "-D", "1", url.path]
    try screenshot.run()
    screenshot.waitUntilExit()
    guard screenshot.terminationStatus == 0 else { fail("Could not capture the test display") }
}

func clickAddWorkspace(pid: Int, capture: URL) throws {
    let deadline = Date().addingTimeInterval(10)
    repeat {
        guard NSWorkspace.shared.frontmostApplication?.processIdentifier == pid_t(pid) else {
            fail("Harnessly is not in front while opening its workspace menu")
        }
        let menus = onscreenWindows().compactMap { row -> CGRect? in
            guard row[kCGWindowOwnerPID as String] as? Int == pid,
                  (row[kCGWindowLayer as String] as? Int ?? 0) > 0 else { return nil }
            return bounds(of: row)
        }
        if !menus.isEmpty {
            try captureDisplay(to: capture)
            let request = VNRecognizeTextRequest()
            request.recognitionLanguages = ["ru-RU", "en-US"]
            try VNImageRequestHandler(url: capture, options: [:]).perform([request])
            let screen = CGDisplayBounds(CGMainDisplayID())
            for line in request.results ?? [] {
                guard let text = line.topCandidates(1).first?.string.lowercased(),
                      text.contains("добавить пространство") else { continue }
                let box = line.boundingBox
                let point = CGPoint(x: screen.minX + screen.width * box.midX,
                                    y: screen.minY + screen.height * (1 - box.midY))
                guard menus.contains(where: { $0.contains(point) }) else { continue }
                click(point)
                print("Clicked the visible Добавить пространство item in Harnessly's workspace menu")
                return
            }
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.10))
    } while Date() < deadline
    if !FileManager.default.fileExists(atPath: capture.path) {
        try captureDisplay(to: capture)
    }
    fail("Could not find Добавить пространство in the visible Harnessly workspace menu")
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

func allowLocalTestNetwork() throws {
    guard ProcessInfo.processInfo.environment["HARNESSLY_TEST_MAC_CI_ALLOW_LOCAL_NETWORK"] == "1" else { return }
    let systemDialog = "com.apple.UserNotificationCenter"
    guard let owner = NSWorkspace.shared.frontmostApplication,
          owner.bundleIdentifier == systemDialog else { return }
    let capture = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".png")
    defer { try? FileManager.default.removeItem(at: capture) }
    try captureDisplay(to: capture)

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
    let point = CGPoint(x: screen.minX + screen.width * button.box.midX,
                        y: screen.minY + screen.height * (1 - button.box.midY))
    let matching = onscreenWindows().compactMap { row -> (id: Int, area: CGFloat)? in
        guard row[kCGWindowOwnerPID as String] as? Int == Int(owner.processIdentifier),
              let id = row[kCGWindowNumber as String] as? Int, let rect = bounds(of: row),
              rect.contains(point) else { return nil }
        return (id, rect.width * rect.height)
    }
    guard let dialog = matching.min(by: { $0.area < $1.area }) else {
        fail("Could not identify the visible local network dialog")
    }
    click(point)
    let deadline = Date().addingTimeInterval(6)
    repeat {
        if !onscreenWindows().contains(where: { $0[kCGWindowNumber as String] as? Int == dialog.id }) {
            print("Allowed the confirmed Harnessly local network prompt on the test runner")
            return
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    } while Date() < deadline
    fail("The local network dialog did not close after clicking Allow")
}

let args = CommandLine.arguments
let workspaceMenu = args.count == 4 && args[2] == "--workspace-menu"
guard args.count == 2 || workspaceMenu, let pid = Int(args[1]), pid > 1,
      let processIdentifier = pid_t(exactly: pid),
      let application = NSRunningApplication(processIdentifier: processIdentifier),
      application.bundleIdentifier == "ru.harnessly.desktop" else {
    fail("Expected the running signed Harnessly process")
}
guard CGPreflightPostEventAccess() else {
    fail("The runner has no permission to post a native mouse event")
}
if workspaceMenu {
    try clickAddWorkspace(pid: pid, capture: URL(fileURLWithPath: args[3]))
    exit(0)
}
print("Foreground before returning by mouse: \(foreground()); target PID \(pid)")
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
try allowLocalTestNetwork()
click(point)
RunLoop.current.run(until: Date().addingTimeInterval(0.8))
if NSWorkspace.shared.frontmostApplication?.processIdentifier != processIdentifier {
    print("Foreground after the first click: \(foreground())")
    try allowLocalTestNetwork()
    if let target = findTitleBar(of: pid, for: 2) { click(target) }
    RunLoop.current.run(until: Date().addingTimeInterval(0.8))
}
print("Posted a native click to the visible Harnessly window; foreground: \(foreground())")
