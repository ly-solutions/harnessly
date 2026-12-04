import AppKit
import ApplicationServices
import Darwin
import ScreenCaptureKit

private struct ComputerRequest {
    let workspace: String
    let conversation: String
    let tool: String
    let arguments: [String: Any]
    let deadline: DispatchTime
    let generation: UInt64

    var scope: String { workspace + "/" + conversation }

    init?(data: Data, deadline: DispatchTime, generation: UInt64) {
        guard let call = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let workspace = call["workspaceId"] as? String,
              let conversation = call["conversationId"] as? String,
              let tool = call["name"] as? String,
              let arguments = call["arguments"] as? [String: Any] else { return nil }
        self.workspace = workspace
        self.conversation = conversation
        self.tool = tool
        self.arguments = arguments
        self.deadline = deadline
        self.generation = generation
    }
}

struct ComputerRefusal: Error {
    let code: String
    let reason: String

    init(_ code: String, _ reason: String) {
        self.code = code
        self.reason = reason
    }
}

private struct IndexedSnapshot {
    let id: String
    let bundle: String
    let pid: pid_t
    let axWindow: AXUIElement?
    let windowID: CGWindowID?
    let bounds: CGRect?
    let elements: [AXUIElement]
    let expiry: DispatchTime
}

@MainActor
final class ComputerUse {
    static let shared = ComputerUse()

    private var snapshots: [String: IndexedSnapshot] = [:]
    private var active = true
    private var locked = false
    private var activeScopes: Set<String> = []
    private var cancellation: UInt64 = 0
    private var observers: [NSObjectProtocol] = []
    private let shield = ScreenShield()

    var shieldEnabled = false

    func observeSession() {
        let session = NSWorkspace.shared.notificationCenter
        observers.append(session.addObserver(forName: NSWorkspace.sessionDidResignActiveNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.active = false
                self.cancel()
            }
        })
        observers.append(session.addObserver(forName: NSWorkspace.willSleepNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.active = false
                self.cancel()
            }
        })
        for name in [NSWorkspace.sessionDidBecomeActiveNotification, NSWorkspace.didWakeNotification] {
            observers.append(session.addObserver(forName: name, object: nil, queue: .main) { _ in
                Task { @MainActor in self.active = true }
            })
        }
        let distributed = DistributedNotificationCenter.default()
        observers.append(distributed.addObserver(forName: Notification.Name("com.apple.screenIsLocked"), object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.locked = true
                self.cancel()
            }
        })
        observers.append(distributed.addObserver(forName: Notification.Name("com.apple.screenIsUnlocked"), object: nil, queue: .main) { _ in
            Task { @MainActor in self.locked = false }
        })
    }

    func cancel() {
        cancellation &+= 1
        snapshots.removeAll()
        shield.close()
    }

    private func ready(_ request: ComputerRequest) throws {
        guard .now() < request.deadline else {
            throw ComputerRefusal("ui_unavailable", "Computer use deadline expired")
        }
        guard request.workspace.withCString({ hl_agent_can_dispatch($0, false, request.generation) }) else {
            throw ComputerRefusal("needs_permission", "Computer use was paused or revoked")
        }
        let session = CGSessionCopyCurrentDictionary() as? [String: Any]
        guard active && !locked, session?[kCGSessionOnConsoleKey as String] as? Bool == true,
              session?[kCGSessionLoginDoneKey as String] as? Bool == true,
              session?["CGSSessionScreenIsLocked"] as? Bool != true else {
            throw ComputerRefusal("ui_unavailable", "This Mac is locked or the user session is inactive")
        }
    }

    fileprivate func run(_ request: ComputerRequest) async -> Data {
        guard activeScopes.count < 16, activeScopes.insert(request.scope).inserted else {
            return refused("ui_unavailable", "Another computer call is in progress for this session, or the Mac is busy")
        }
        defer { activeScopes.remove(request.scope) }
        let epoch = cancellation
        let check = {
            guard self.cancellation == epoch else {
                throw ComputerRefusal("ui_unavailable", "Computer use stopped during this call")
            }
            try self.ready(request)
        }
        do {
            try check()
            guard AXIsProcessTrusted(), CGPreflightScreenCaptureAccess() else {
                throw ComputerRefusal("needs_permission", "Grant Accessibility and Screen Recording to Harnessly Agent in macOS")
            }
            if shieldEnabled, request.tool != "computer_list_apps" {
                try shield.open(scope: request.scope) { [weak self] in
                    self?.cancellation &+= 1
                    self?.snapshots.removeAll()
                    hl_agent_pause(true)
                }
            }
            let content: [[String: Any]]
            switch request.tool {
            case "computer_list_apps":
                let apps = NSWorkspace.shared.runningApplications.compactMap { app -> [String: Any]? in
                    guard app.activationPolicy == .regular, let bundle = app.bundleIdentifier,
                          protected(app: bundle, name: app.localizedName) == false else { return nil }
                    return ["app": bundle, "name": app.localizedName ?? bundle]
                }
                content = [text(apps)]
            case "computer_snapshot":
                content = try await snapshot(request, check: check)
            case "computer_zoom":
                content = try await zoom(request)
            case "computer_click", "computer_type":
                content = try interact(request)
            default:
                throw ComputerRefusal("invalid_request", "Unknown computer tool")
            }
            do {
                try check()
            } catch {
                if request.tool == "computer_click" || request.tool == "computer_type" {
                    throw ComputerRefusal("outcome_unknown", "Input may have been applied before the interruption")
                }
                throw error
            }
            return try JSONSerialization.data(withJSONObject: [
                "version": HLAgentXPCVersion, "result": ["content": content],
            ])
        } catch let refusal as ComputerRefusal {
            return refused(refusal.code, refusal.reason)
        } catch {
            return refused("ui_unavailable", "The requested Mac window is unavailable")
        }
    }

    private func snapshot(_ request: ComputerRequest, check: () throws -> Void) async throws -> [[String: Any]] {
        guard let bundle = request.arguments["app"] as? String, !bundle.isEmpty else {
            throw ComputerRefusal("invalid_request", "Provide a running application's bundle ID")
        }
        guard let app = NSRunningApplication.runningApplications(withBundleIdentifier: bundle).first,
              app.activationPolicy == .regular else { throw ComputerRefusal("target_closed", "The app is closed") }
        guard !protected(app: bundle, name: app.localizedName) else {
            throw ComputerRefusal("needs_permission", "That app is protected from computer use")
        }
        let mode = request.arguments["mode"] as? String ?? "som"
        guard ["som", "ax", "vision"].contains(mode) else {
            throw ComputerRefusal("invalid_request", "Unknown snapshot mode")
        }
        let pid = app.processIdentifier
        let ax = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(ax, 0.1)
        let axWindow = activeWindow(ax)
        let expectedBounds = axWindow.flatMap(frame)
        let windows = try await availableWindows(pid: pid)
        let scWindow = windows.first { window in
            expectedBounds.map { matches(window.frame, $0) } ?? true
        }
        try check()
        let bounds = scWindow?.frame ?? expectedBounds
        var elements: [AXUIElement] = []
        var rows: [[String: Any]] = []
        var remaining = 350
        if mode != "vision", let axWindow {
            try await index(axWindow, origin: bounds?.origin ?? .zero, level: 0, remaining: &remaining,
                            elements: &elements, rows: &rows, check: check)
        }
        guard axWindow != nil || scWindow != nil else { throw ComputerRefusal("target_closed", "The app has no available window") }
        let id = UUID().uuidString
        var info: [String: Any] = ["snapshot": id, "app": bundle, "elements": rows, "mode": mode]
        if mode != "vision" {
            info["degraded"] = remaining == 0 || rows.count == 250 || !rows.contains { row in
                (row["actions"] as? [String])?.contains(kAXPressAction) == true
                    || ["AXTextField", "AXTextArea", "AXComboBox"].contains(row["role"] as? String ?? "")
            }
        }
        if let bounds {
            info["window"] = ["width": bounds.width, "height": bounds.height]
        }
        var image: [String: Any]?
        if mode != "ax" {
            guard let scWindow else { throw ComputerRefusal("ui_unavailable", "No capturable window matches the active document") }
            let frame = try await capture(scWindow)
            try check()
            info["image"] = ["width": frame.width, "height": frame.height]
            image = try screenshotContent(frame, marks: mode == "som" ? rows : [], window: scWindow.frame.size)
        }
        try check()
        if let axWindow {
            guard let current = activeWindow(ax), CFEqual(current, axWindow),
                  expectedBounds.map({ old in frame(current).map { matches($0, old) } ?? false }) ?? true else {
                throw ComputerRefusal("stale_document", "The active window changed during capture")
            }
        }
        snapshots = snapshots.filter { $0.value.expiry > .now() }
        if snapshots.count >= 64, let oldest = snapshots.min(by: { $0.value.expiry < $1.value.expiry })?.key {
            snapshots.removeValue(forKey: oldest)
        }
        snapshots[request.scope] = IndexedSnapshot(id: id, bundle: bundle, pid: pid, axWindow: axWindow,
                                                    windowID: scWindow?.windowID, bounds: bounds,
                                                    elements: elements, expiry: .now() + .seconds(90))
        return [text(info)] + (image.map { [$0] } ?? [])
    }

    private func checkedSnapshot(_ request: ComputerRequest) throws -> IndexedSnapshot {
        guard let snap = snapshots[request.scope], request.arguments["snapshot"] as? String == snap.id,
              .now() < snap.expiry else { throw ComputerRefusal("stale_document", "Take a fresh snapshot") }
        guard let target = NSRunningApplication(processIdentifier: snap.pid), target.bundleIdentifier == snap.bundle else {
            throw ComputerRefusal("target_closed", "The snapshot app is closed")
        }
        let app = AXUIElementCreateApplication(snap.pid)
        if let oldWindow = snap.axWindow {
            guard let current = activeWindow(app), CFEqual(current, oldWindow) else {
                throw ComputerRefusal("stale_document", "The app's window changed")
            }
        }
        try ready(request)
        return snap
    }

    private func zoom(_ request: ComputerRequest) async throws -> [[String: Any]] {
        let snap = try checkedSnapshot(request)
        guard let window = try await availableWindows(pid: snap.pid).first(where: { $0.windowID == snap.windowID }) else {
            throw ComputerRefusal("target_closed", "The snapshot window is closed")
        }
        guard let x = scalar(request.arguments["x"]), let y = scalar(request.arguments["y"]),
              let width = scalar(request.arguments["width"]), let height = scalar(request.arguments["height"]),
              width > 0, height > 0, x >= 0, y >= 0, x + width <= window.frame.width, y + height <= window.frame.height else {
            throw ComputerRefusal("invalid_request", "The crop must fit within the captured window")
        }
        let crop = CGRect(x: x, y: y, width: width, height: height)
        guard let bounds = snap.bounds, matches(bounds, window.frame) else {
            throw ComputerRefusal("stale_document", "The window moved or changed size")
        }
        let image = try await capture(window, crop: crop)
        _ = try checkedSnapshot(request)
        return [try screenshotContent(image, marks: [], window: crop.size)]
    }

    private func interact(_ request: ComputerRequest) throws -> [[String: Any]] {
        let snap = try checkedSnapshot(request)
        if let index = request.arguments["element"] as? Int {
            guard index > 0, index <= snap.elements.count else {
                throw ComputerRefusal("stale_document", "The element is absent from the snapshot")
            }
            let element = snap.elements[index - 1]
            guard let role = attribute(element, kAXRoleAttribute) as? String, !isSecure(element, role: role) else {
                throw ComputerRefusal("needs_permission", "The selected element is inaccessible or protected")
            }
            if request.tool == "computer_type" {
                guard let text = request.arguments["text"] as? String, text.utf16.count <= 8_192 else {
                    throw ComputerRefusal("invalid_request", "Text up to 8192 UTF-16 code units is required")
                }
                try ready(request)
                var settable: DarwinBoolean = false
                let status = AXUIElementIsAttributeSettable(element, kAXValueAttribute as CFString, &settable)
                if status == .success && settable.boolValue {
                    try verifyAction(AXUIElementSetAttributeValue(element, kAXValueAttribute as CFString, text as CFString))
                } else {
                    guard status == .success || status == .attributeUnsupported else {
                        try verifyAction(status)
                        throw ComputerRefusal("ui_unavailable", "Text field is unavailable")
                    }
                    try typeIntoFocusedElement(snap, element: element, text: text)
                }
            } else {
                let actions = availableActions(element)
                if actions.contains(kAXPressAction) {
                    try ready(request)
                    try verifyAction(AXUIElementPerformAction(element, kAXPressAction as CFString))
                } else if let area = frame(element) {
                    try pointClick(snap, point: CGPoint(x: area.midX, y: area.midY))
                } else {
                    throw ComputerRefusal("ui_unavailable", "No accessible click action or bounds")
                }
            }
        } else {
            guard request.tool == "computer_click", let x = scalar(request.arguments["x"]),
                  let y = scalar(request.arguments["y"]), let bounds = snap.bounds,
                  x >= 0, y >= 0, x < bounds.width, y < bounds.height else {
                throw ComputerRefusal("invalid_request", "Provide an indexed element or a point inside the window")
            }
            try pointClick(snap, point: CGPoint(x: bounds.minX + x, y: bounds.minY + y))
        }
        snapshots.removeValue(forKey: request.scope)
        return [text(["applied": true, "next": "Take a fresh snapshot"])]
    }

    private func verifyAction(_ status: AXError) throws {
        switch status {
        case .success: return
        case .invalidUIElement: throw ComputerRefusal("stale_document", "The AX element is stale")
        case .actionUnsupported, .attributeUnsupported, .notImplemented:
            throw ComputerRefusal("ui_unavailable", "The requested AX operation is unavailable")
        default: throw ComputerRefusal("outcome_unknown", "Accessibility did not confirm the action")
        }
    }

    private func pointClick(_ snap: IndexedSnapshot, point: CGPoint) throws {
        guard let bounds = snap.bounds, bounds.contains(point), NSWorkspace.shared.frontmostApplication?.processIdentifier == snap.pid else {
            throw ComputerRefusal("ui_unavailable", "Pointer input requires the target app in front")
        }
        var atPoint: AXUIElement?
        var owner: pid_t = 0
        guard AXUIElementCopyElementAtPosition(AXUIElementCreateSystemWide(), Float(point.x), Float(point.y), &atPoint) == .success,
              let atPoint, AXUIElementGetPid(atPoint, &owner) == .success, owner == snap.pid,
              let role = attribute(atPoint, kAXRoleAttribute) as? String, !isSecure(atPoint, role: role),
              let down = CGEvent(mouseEventSource: nil, mouseType: .leftMouseDown, mouseCursorPosition: point, mouseButton: .left),
              let up = CGEvent(mouseEventSource: nil, mouseType: .leftMouseUp, mouseCursorPosition: point, mouseButton: .left) else {
            throw ComputerRefusal("ui_unavailable", "The selected point is obscured or protected")
        }
        post(down, up, pid: snap.pid)
    }

    private func typeIntoFocusedElement(_ snap: IndexedSnapshot, element: AXUIElement, text: String) throws {
        let app = AXUIElementCreateApplication(snap.pid)
        guard NSWorkspace.shared.frontmostApplication?.processIdentifier == snap.pid,
              let focused = attribute(app, kAXFocusedUIElementAttribute),
              CFEqual(focused, element),
              let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
              let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) else {
            throw ComputerRefusal("ui_unavailable", "Keyboard input requires focus in the target element")
        }
        let utf16 = Array(text.utf16)
        utf16.withUnsafeBufferPointer {
            down.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
            up.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
        }
        post(down, up, pid: snap.pid)
    }

    private func post(_ down: CGEvent, _ up: CGEvent, pid: pid_t) {
        for event in [down, up] {
            event.setIntegerValueField(.eventSourceUserData, value: ScreenShield.syntheticEvent)
            event.postToPid(pid)
        }
    }
}

private func availableWindows(pid: pid_t) async throws -> [SCWindow] {
    let available = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: false)
    return available.windows.filter { window in
        guard let owner = window.owningApplication,
              owner.processID == pid, window.isOnScreen, window.windowLayer == 0,
              !protected(app: owner.bundleIdentifier, name: owner.applicationName) else { return false }
        return window.frame.width > 1 && window.frame.height > 1
    }
}

private func matches(_ a: CGRect, _ b: CGRect) -> Bool {
    abs(a.minX - b.minX) < 2 && abs(a.minY - b.minY) < 2
        && abs(a.width - b.width) < 3 && abs(a.height - b.height) < 3
}

private func capture(_ window: SCWindow, crop: CGRect? = nil) async throws -> CGImage {
    let filter = SCContentFilter(desktopIndependentWindow: window)
    let config = SCStreamConfiguration()
    let size = window.frame.size
    let nativeScale = max(1, CGFloat(filter.pointPixelScale))
    let scale = crop == nil ? min(nativeScale, 1280 / size.width, 720 / size.height) : nativeScale
    let width = max(1, Int((size.width * scale).rounded(.down)))
    let height = max(1, Int((size.height * scale).rounded(.down)))
    guard width <= 12_288, height <= 12_288, width * height <= 48_000_000 else {
        throw ComputerRefusal("invalid_request", "The source window exceeds the native capture limit")
    }
    if let crop, crop.width * scale > 5_120 || crop.height * scale > 5_120 {
        throw ComputerRefusal("invalid_request", "The crop exceeds the image limit")
    }
    config.width = width
    config.height = height
    config.showsCursor = false
    config.ignoreShadowsSingleWindow = true
    let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
    if let crop {
        // ScreenCaptureKit ignores sourceRect for single-window capture.
        let sx = CGFloat(image.width) / size.width
        let sy = CGFloat(image.height) / size.height
        let rectangle = CGRect(x: crop.minX * sx, y: crop.minY * sy,
                               width: crop.width * sx, height: crop.height * sy).integral
        guard let result = image.cropping(to: rectangle) else {
            throw ComputerRefusal("ui_unavailable", "The screenshot crop is unavailable")
        }
        return result
    }
    return image
}

@MainActor
private func screenshotContent(_ source: CGImage, marks: [[String: Any]], window: CGSize) throws -> [String: Any] {
    var image = source
    if !marks.isEmpty, let context = CGContext(data: nil, width: source.width, height: source.height,
                                              bitsPerComponent: 8, bytesPerRow: 0,
                                              space: CGColorSpaceCreateDeviceRGB(),
                                              bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) {
        let size = CGSize(width: source.width, height: source.height)
        context.draw(source, in: CGRect(origin: .zero, size: size))
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: false)
        let style: [NSAttributedString.Key: Any] = [
            .font: NSFont.monospacedDigitSystemFont(ofSize: 11, weight: .semibold),
            .foregroundColor: NSColor.white,
        ]
        var labels: [CGRect] = []
        for mark in marks.reversed() {
            guard labels.count < 64, let id = mark["id"] as? Int,
                  let actions = mark["actions"] as? [String], !actions.isEmpty,
                  let box = mark["frame"] as? [String: CGFloat], let x = box["x"], let y = box["y"],
                  let w = box["width"], let h = box["height"] else { continue }
            let rect = CGRect(x: x * size.width / window.width,
                              y: size.height - (y + h) * size.height / window.height,
                              width: w * size.width / window.width, height: h * size.height / window.height)
                .intersection(CGRect(origin: .zero, size: size))
            guard rect.width >= 4, rect.height >= 4, !rect.isNull else { continue }
            let label = NSAttributedString(string: String(id), attributes: style)
            let fit = label.size()
            let pill = CGRect(x: min(rect.minX, size.width - fit.width - 6),
                              y: min(max(rect.minY, rect.maxY - fit.height - 2), size.height - fit.height - 2),
                              width: fit.width + 6, height: fit.height + 2)
            guard !labels.contains(where: { $0.intersects(pill) }) else { continue }
            labels.append(pill)
            NSColor.systemBlue.setStroke()
            NSBezierPath(rect: rect).stroke()
            NSColor(calibratedRed: 0.05, green: 0.27, blue: 0.68, alpha: 0.95).setFill()
            NSBezierPath(roundedRect: pill, xRadius: 3, yRadius: 3).fill()
            label.draw(at: CGPoint(x: pill.minX + 3, y: pill.minY + 1))
        }
        NSGraphicsContext.restoreGraphicsState()
        image = context.makeImage() ?? source
    }
    guard let bytes = NSBitmapImageRep(cgImage: image).representation(using: .jpeg, properties: [.compressionFactor: 0.75]),
          bytes.count <= 8 * 1024 * 1024 else { throw ComputerRefusal("ui_unavailable", "The captured image is too large") }
    return ["type": "image", "mimeType": "image/jpeg", "data": bytes.base64EncodedString()]
}

private func protected(app: String, name: String?) -> Bool {
    let id = app.lowercased()
    if id.hasPrefix("ru.harnessly.") || id.hasPrefix("io.harnessly.") || id.hasPrefix("com.apple.security") { return true }
    let forbidden = [
        "com.apple.terminal", "com.googlecode.iterm2", "dev.warp.warp-stable", "com.mitchellh.ghostty",
        "com.apple.loginwindow", "com.apple.systempreferences", "com.apple.systemsettings",
        "com.apple.keychainaccess", "com.apple.passwords", "com.apple.screensaver.engine",
    ]
    if forbidden.contains(id) { return true }
    let haystack = id + " " + (name?.lowercased() ?? "")
    return ["1password", "bitwarden", "keepass", "keepersecurity", "lastpass", "dashlane", "protonpass", "enpass"].contains {
        haystack.contains($0)
    }
}

private func attribute(_ element: AXUIElement, _ key: String) -> CFTypeRef? {
    var value: CFTypeRef?
    guard AXUIElementCopyAttributeValue(element, key as CFString, &value) == .success else { return nil }
    return value
}

private func activeWindow(_ app: AXUIElement) -> AXUIElement? {
    if let window = attribute(app, kAXFocusedWindowAttribute), CFGetTypeID(window) == AXUIElementGetTypeID() {
        return (window as! AXUIElement)
    }
    return (attribute(app, kAXWindowsAttribute) as? [AXUIElement])?.first
}

private func availableActions(_ element: AXUIElement) -> [String] {
    var raw: CFArray?
    _ = AXUIElementCopyActionNames(element, &raw)
    return raw as? [String] ?? []
}

private func frame(_ element: AXUIElement) -> CGRect? {
    guard let position = attribute(element, kAXPositionAttribute), CFGetTypeID(position) == AXValueGetTypeID(),
          let size = attribute(element, kAXSizeAttribute), CFGetTypeID(size) == AXValueGetTypeID() else { return nil }
    var point = CGPoint.zero
    var dimensions = CGSize.zero
    guard AXValueGetValue(position as! AXValue, .cgPoint, &point), AXValueGetValue(size as! AXValue, .cgSize, &dimensions),
          [point.x, point.y, dimensions.width, dimensions.height].allSatisfy(\.isFinite) else { return nil }
    return CGRect(origin: point, size: dimensions)
}

private func isSecure(_ element: AXUIElement, role: String) -> Bool {
    let subrole = attribute(element, kAXSubroleAttribute) as? String
    return role == "AXSecureTextField" || subrole == "AXSecureTextField"
}

@MainActor
private func index(
    _ element: AXUIElement, origin: CGPoint, level: Int, remaining: inout Int, elements: inout [AXUIElement],
    rows: inout [[String: Any]], check: () throws -> Void
) async throws {
    guard remaining > 0, level <= 12, elements.count < 250 else { return }
    remaining -= 1
    if remaining.isMultiple(of: 6) { await Task.yield() }
    try check()
    guard let role = attribute(element, kAXRoleAttribute) as? String,
          !isSecure(element, role: role) else { return }
    elements.append(element)
    let title = attribute(element, kAXTitleAttribute) as? String ?? attribute(element, kAXDescriptionAttribute) as? String ?? ""
    var entry: [String: Any] = ["id": elements.count, "role": role, "name": String(title.prefix(400)),
                                "level": level, "actions": availableActions(element)]
    if let frame = frame(element) {
        entry["frame"] = ["x": frame.minX - origin.x, "y": frame.minY - origin.y, "width": frame.width, "height": frame.height]
    }
    if let value = attribute(element, kAXValueAttribute) as? String {
        entry["value"] = String(value.prefix(400))
    }
    rows.append(entry)
    var rawChildren: CFArray?
    if level < 12, remaining > 0, elements.count < 250,
       AXUIElementCopyAttributeValues(element, kAXChildrenAttribute as CFString, 0, remaining, &rawChildren) == .success,
       let children = rawChildren as? [AXUIElement] {
        for child in children {
            try await index(child, origin: origin, level: level + 1, remaining: &remaining,
                            elements: &elements, rows: &rows, check: check)
            if remaining == 0 || elements.count >= 250 { break }
        }
    }
}

private func scalar(_ value: Any?) -> CGFloat? {
    guard let number = value as? NSNumber, CFGetTypeID(number) != CFBooleanGetTypeID(), number.doubleValue.isFinite else { return nil }
    return CGFloat(number.doubleValue)
}

private func text(_ payload: Any) -> [String: Any] {
    let data = try! JSONSerialization.data(withJSONObject: payload, options: [.sortedKeys])
    return ["type": "text", "text": String(decoding: data, as: UTF8.self)]
}

@_cdecl("hl_app_computer")
func appComputer(_ input: UnsafePointer<CChar>, _ deadlineMs: UInt64, _ generation: UInt64) -> UnsafeMutablePointer<CChar>? {
    let nowMs = UInt64(Date().timeIntervalSince1970 * 1_000)
    guard deadlineMs > nowMs, deadlineMs - nowMs <= 60_000 else { return nil }
    let deadline = DispatchTime.now() + .milliseconds(Int(deadlineMs - nowMs))
    let data = Data(String(cString: input).utf8)
    let box = ReplyBox()
    Task { @MainActor in
        guard let request = ComputerRequest(data: data, deadline: deadline, generation: generation) else {
            box.finish(refused("invalid_request", "Malformed computer call"))
            return
        }
        let reply = await ComputerUse.shared.run(request)
        box.finish(reply)
    }
    guard let data = box.wait(until: deadline), let reply = String(data: data, encoding: .utf8) else { return nil }
    return strdup(reply)
}
