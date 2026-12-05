import AppKit
import ApplicationServices
import CoreGraphics
import Foundation
import Vision

func log(_ message: String) {
    FileHandle.standardError.write(Data("\(message)\n".utf8))
}

func fail(_ message: String) -> Never {
    log(message)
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

func click(_ point: CGPoint, recipient: pid_t? = nil, windowNumber: Int? = nil) {
    guard let down = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left),
          let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) else {
        fail("CoreGraphics could not create the native mouse click")
    }
    if let windowNumber {
        for event in [down, up] {
            event.setIntegerValueField(.mouseEventWindowUnderMousePointer, value: Int64(windowNumber))
            event.setIntegerValueField(.mouseEventWindowUnderMousePointerThatCanHandleThisEvent, value: Int64(windowNumber))
        }
    }
    if let recipient { down.postToPid(recipient) }
    else { down.post(tap: .cghidEventTap) }
    Thread.sleep(forTimeInterval: 0.04)
    if let recipient { up.postToPid(recipient) }
    else { up.post(tap: .cghidEventTap) }
}

func captureDisplay(to url: URL) throws {
    let screenshot = Process()
    screenshot.executableURL = URL(fileURLWithPath: "/usr/sbin/screencapture")
    screenshot.arguments = ["-x", "-D", "1", url.path]
    try screenshot.run()
    screenshot.waitUntilExit()
    guard screenshot.terminationStatus == 0 else { fail("Could not capture the test display") }
}

func clickAddWorkspace(pid: Int, anchor: CGPoint, capture: URL) throws {
    func openWorkspaceMenu(recipient: pid_t? = nil) {
        if NSWorkspace.shared.frontmostApplication?.processIdentifier != pid_t(pid),
           let titleBar = findTitleBar(of: pid, for: 2) {
            click(titleBar, recipient: pid_t(pid))
            RunLoop.current.run(until: Date().addingTimeInterval(0.5))
        }
        let target = onscreenWindows().first { row in
            (row[kCGWindowLayer as String] as? Int) == 0 && bounds(of: row)?.contains(anchor) == true
        }
        guard target?[kCGWindowOwnerPID as String] as? Int == pid,
              let windowNumber = target?[kCGWindowNumber as String] as? Int,
              NSWorkspace.shared.frontmostApplication?.processIdentifier == pid_t(pid) else {
            fail("Workspace switcher at \(anchor) does not belong to the frontmost Harnessly window")
        }
        click(anchor, recipient: recipient, windowNumber: windowNumber)
    }
    var networkPrompts = try allowLocalTestNetwork(inspectVisible: true) ? 1 : 0
    openWorkspaceMenu()
    var retryAt = Date().addingTimeInterval(2)
    var openingAttempts = 1
    let deadline = Date().addingTimeInterval(25)
    repeat {
        if networkPrompts < 2, NSWorkspace.shared.frontmostApplication?.processIdentifier != pid_t(pid),
           try allowLocalTestNetwork(inspectVisible: true) {
            networkPrompts += 1
            openWorkspaceMenu()
            retryAt = Date().addingTimeInterval(2)
        }
        guard NSWorkspace.shared.frontmostApplication?.processIdentifier == pid_t(pid) else {
            fail("Harnessly is not in front while opening its workspace menu")
        }
        let menus = onscreenWindows().compactMap { row -> (id: Int, rect: CGRect)? in
            guard row[kCGWindowOwnerPID as String] as? Int == pid,
                  (row[kCGWindowLayer as String] as? Int ?? 0) > 0,
                  let id = row[kCGWindowNumber as String] as? Int, let rect = bounds(of: row),
                  rect.width >= 150, rect.height >= 48 else { return nil }
            return (id, rect)
        }
        if !menus.isEmpty {
            try captureDisplay(to: capture)
            let request = VNRecognizeTextRequest()
            let languages = try request.supportedRecognitionLanguages()
            request.recognitionLanguages = ["ru-RU", "en-US"].filter(languages.contains)
            try VNImageRequestHandler(url: capture, options: [:]).perform([request])
            let screen = CGDisplayBounds(CGMainDisplayID())
            for line in request.results ?? [] {
                guard let text = line.topCandidates(1).first?.string.lowercased(),
                      text.contains("добавить пространство") else { continue }
                let box = line.boundingBox
                let point = CGPoint(x: screen.minX + screen.width * box.midX,
                                    y: screen.minY + screen.height * (1 - box.midY))
                guard let menu = menus.first(where: { $0.rect.contains(point) }),
                      NSWorkspace.shared.frontmostApplication?.processIdentifier == pid_t(pid) else { continue }
                guard abs(menu.rect.minX - anchor.x) < 60, abs(menu.rect.minY - anchor.y) < 60 else {
                    fail("Workspace menu opened at \(menu.rect) away from its button at \(anchor)")
                }
                guard let move = CGEvent(mouseEventSource: nil, mouseType: .mouseMoved, mouseCursorPosition: point, mouseButton: .left) else {
                    fail("CoreGraphics could not move onto the visible workspace menu item")
                }
                move.setIntegerValueField(.mouseEventWindowUnderMousePointer, value: Int64(menu.id))
                move.post(tap: .cghidEventTap)
                RunLoop.current.run(until: Date().addingTimeInterval(0.3))
                func closedAfterClick() -> Bool {
                    let closeDeadline = Date().addingTimeInterval(2)
                    repeat {
                        if !onscreenWindows().contains(where: {
                            $0[kCGWindowNumber as String] as? Int == menu.id
                                && ($0[kCGWindowAlpha as String] as? Double ?? 1) > 0
                        }) { return true }
                        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
                    } while Date() < closeDeadline
                    return false
                }
                click(point, windowNumber: menu.id)
                if !closedAfterClick() {
                    guard NSWorkspace.shared.frontmostApplication?.processIdentifier == pid_t(pid) else {
                        fail("Harnessly lost focus while selecting the workspace menu item")
                    }
                    click(point, recipient: pid_t(pid), windowNumber: menu.id)
                    if !closedAfterClick() {
                        guard pressVisibleMenuItem(at: point, pid: pid_t(pid)), closedAfterClick() else {
                            fail("The workspace menu remained open after native clicks")
                        }
                    }
                }
                log("Clicked the visible Добавить пространство item and the workspace menu closed")
                return
            }
        }
        if networkPrompts < 2, try allowLocalTestNetwork(inspectVisible: true) {
            networkPrompts += 1
            openWorkspaceMenu()
            retryAt = Date().addingTimeInterval(2)
        } else if menus.isEmpty, openingAttempts < 3, Date() >= retryAt {
            openingAttempts += 1
            openWorkspaceMenu(recipient: pid_t(pid))
            retryAt = Date().addingTimeInterval(2)
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.10))
    } while Date() < deadline
    if !FileManager.default.fileExists(atPath: capture.path) {
        try captureDisplay(to: capture)
    }
    fail("Could not find Добавить пространство in the visible Harnessly workspace menu")
}

func pressVisibleMenuItem(at point: CGPoint, pid: pid_t) -> Bool {
    guard AXIsProcessTrusted(), NSWorkspace.shared.frontmostApplication?.processIdentifier == pid else { return false }
    var match: AXUIElement?
    let app = AXUIElementCreateApplication(pid)
    guard AXUIElementCopyElementAtPosition(app, Float(point.x), Float(point.y), &match) == .success,
          let item = match else { return false }
    var owner: pid_t = 0
    var role: CFTypeRef?
    var title: CFTypeRef?
    guard AXUIElementGetPid(item, &owner) == .success, owner == pid,
          AXUIElementCopyAttributeValue(item, kAXRoleAttribute as CFString, &role) == .success,
          role as? String == kAXMenuItemRole,
          AXUIElementCopyAttributeValue(item, kAXTitleAttribute as CFString, &title) == .success,
          (title as? String)?.hasPrefix("Добавить пространство") == true else { return false }
    log("Pressing the same visible workspace menu item through macOS Accessibility")
    return AXUIElementPerformAction(item, kAXPressAction as CFString) == .success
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

func allowLocalTestNetwork(inspectVisible: Bool = false) throws -> Bool {
    guard ProcessInfo.processInfo.environment["HARNESSLY_TEST_MAC_CI_ALLOW_LOCAL_NETWORK"] == "1" else { return false }
    let systemDialog = "com.apple.UserNotificationCenter"
    let front = NSWorkspace.shared.frontmostApplication
    let frontIsDialog = front?.bundleIdentifier == systemDialog
    let visible = inspectVisible ? onscreenWindows() : []
    let owner = frontIsDialog ? front : NSRunningApplication.runningApplications(withBundleIdentifier: systemDialog).first { app in
        visible.contains { row in
            row[kCGWindowOwnerPID as String] as? Int == Int(app.processIdentifier)
        }
    }
    guard let owner else { return false }
    log("Capturing the visible macOS consent dialog")
    let capture = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString + ".png")
    defer { try? FileManager.default.removeItem(at: capture) }
    try captureDisplay(to: capture)

    func consentButton(_ level: VNRequestTextRecognitionLevel) throws -> CGRect? {
        let request = VNRecognizeTextRequest()
        request.recognitionLevel = level
        let languages = try request.supportedRecognitionLanguages()
        request.recognitionLanguages = ["en-US", "ru-RU"].filter(languages.contains)
        try VNImageRequestHandler(url: capture, options: [:]).perform([request])
        let lines = (request.results ?? []).compactMap { observation in
            observation.topCandidates(1).first.map {
                (text: $0.string.trimmingCharacters(in: .whitespacesAndNewlines), box: observation.boundingBox)
            }
        }
        let message = lines.map { $0.text }.joined(separator: " ").lowercased()
        let hasTitle = message.contains("harnessly") && message.contains("to find")
            && (message.contains("devices on local network") || message.contains("devices on your local network"))
        let hasDescription = message.contains("разрешите harnessly") && message.contains("локальной сети")
        let deny = lines.first { line in
            let label = line.text.lowercased().replacingOccurrences(of: "’", with: "'")
            return label == "don't allow" || label == "dont allow" || label == "не разрешать"
        }
        guard hasTitle || hasDescription, let deny else { return nil }
        return lines.first { line in
            let label = line.text.lowercased()
            return (label == "allow" || label == "разрешить")
                && line.box.midX > deny.box.midX && abs(line.box.midY - deny.box.midY) < 0.02
        }?.box
    }

    log("Reading the visible consent dialog labels")
    var button = try consentButton(.fast)
    if button == nil {
        log("Reading the consent dialog again with accurate text recognition")
        button = try consentButton(.accurate)
    }
    guard let button, !frontIsDialog || NSWorkspace.shared.frontmostApplication?.processIdentifier == owner.processIdentifier else {
        if !frontIsDialog { return false }
        if let logPath = ProcessInfo.processInfo.environment["E2E_LOGS_DIR"] {
            let target = URL(fileURLWithPath: logPath).appendingPathComponent("consent-dialog.png")
            try? FileManager.default.copyItem(at: capture, to: target)
        }
        fail("A different system dialog is in front of the Harnessly window")
    }
    let screen = CGDisplayBounds(CGMainDisplayID())
    let point = CGPoint(x: screen.minX + screen.width * button.midX,
                        y: screen.minY + screen.height * (1 - button.midY))
    let matching = onscreenWindows().compactMap { row -> (id: Int, area: CGFloat)? in
        guard row[kCGWindowOwnerPID as String] as? Int == Int(owner.processIdentifier),
              let id = row[kCGWindowNumber as String] as? Int, let rect = bounds(of: row),
              rect.contains(point) else { return nil }
        return (id, rect.width * rect.height)
    }
    guard let dialog = matching.min(by: { $0.area < $1.area }) else {
        if !frontIsDialog { return false }
        fail("Could not identify the visible local network dialog")
    }
    log("Clicking Allow on the verified Harnessly consent dialog")
    click(point)
    let deadline = Date().addingTimeInterval(6)
    repeat {
        if !onscreenWindows().contains(where: { $0[kCGWindowNumber as String] as? Int == dialog.id }) {
            log("Allowed the confirmed Harnessly local network prompt on the test runner")
            return true
        }
        RunLoop.current.run(until: Date().addingTimeInterval(0.05))
    } while Date() < deadline
    fail("The local network dialog did not close after clicking Allow")
}

let args = CommandLine.arguments
let workspaceMenu = args.count == 6 && args[2] == "--workspace-menu"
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
    guard let x = Double(args[4]), x.isFinite, let y = Double(args[5]), y.isFinite else {
        fail("Expected finite screen coordinates for the workspace switcher")
    }
    try clickAddWorkspace(pid: pid, anchor: CGPoint(x: x, y: y), capture: URL(fileURLWithPath: args[3]))
    exit(0)
}
log("Foreground before returning by mouse: \(foreground()); target PID \(pid)")
var allowedNetwork = try allowLocalTestNetwork()

let exposed = findTitleBar(of: pid, for: 1)
if exposed == nil,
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

if !allowedNetwork { allowedNetwork = try allowLocalTestNetwork() }
guard let point = findTitleBar(of: pid, for: 8) else {
    for row in onscreenWindows().prefix(12) {
        let owner = row[kCGWindowOwnerName as String] ?? "unknown"
        let layer = row[kCGWindowLayer as String] ?? "unknown"
        let bounds = row[kCGWindowBounds as String] ?? "unknown"
        print("Onscreen window: owner=\(owner) layer=\(layer) bounds=\(bounds)")
    }
    fail("Harnessly has no exposed title bar to click; foreground: \(foreground())")
}
log("Clicking the exposed Harnessly title bar at \(point)")
click(point)
RunLoop.current.run(until: Date().addingTimeInterval(0.8))
if NSWorkspace.shared.frontmostApplication?.processIdentifier != processIdentifier {
    log("Foreground after the first click: \(foreground())")
    if !allowedNetwork { _ = try allowLocalTestNetwork() }
    _ = application.activate()
    for _ in 0..<4 {
        guard let target = findTitleBar(of: pid, for: 2) else { continue }
        log("Sending the native title-bar click to Harnessly PID \(pid) at \(target)")
        click(target, recipient: processIdentifier)
        RunLoop.current.run(until: Date().addingTimeInterval(0.8))
        if NSWorkspace.shared.frontmostApplication?.processIdentifier == processIdentifier { break }
    }
}
guard NSWorkspace.shared.frontmostApplication?.processIdentifier == processIdentifier else {
    fail("Harnessly did not become the foreground application after native clicks; foreground: \(foreground())")
}
log("Posted a native click to the visible Harnessly window; foreground: \(foreground())")
