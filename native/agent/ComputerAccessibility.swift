import AppKit
import ApplicationServices
import Darwin
import Foundation

@MainActor
final class ComputerAXObservers {
    private typealias Register = @convention(c) (AXObserver, AXUIElement, CFString, UnsafeMutableRawPointer?) -> AXError
    private let registerRemote: Register? = {
        let process = UnsafeMutableRawPointer(bitPattern: -2)   // RTLD_DEFAULT
        let raw = dlsym(process, "AXObserverAddNotificationAndCheckRemote")
            ?? dlsym(process, "_AXObserverAddNotificationAndCheckRemote")
        return raw.map { unsafeBitCast($0, to: Register.self) }
    }()

    private struct Entry {
        let observer: AXObserver
        let launchDate: Date?
    }

    private var entries: [pid_t: Entry] = [:]

    func observe(_ app: NSRunningApplication, root: AXUIElement) -> Bool {
        let bundle = app.bundleIdentifier?.lowercased() ?? ""
        let chromium = ["com.google.chrome", "com.microsoft.edgemac", "com.brave.browser", "org.chromium.chromium"]
            .contains { bundle.hasPrefix($0) }
        let electron = app.bundleURL.map {
            FileManager.default.fileExists(atPath: $0.appendingPathComponent("Contents/Frameworks/Electron Framework.framework").path)
        } == true
        guard chromium || electron else { return false }

        for (pid, entry) in entries {
            if NSRunningApplication(processIdentifier: pid).map({ $0.launchDate == entry.launchDate }) != true {
                remove(pid)
            }
        }
        _ = AXUIElementSetAttributeValue(root, "AXManualAccessibility" as CFString, kCFBooleanTrue)
        if entries[app.processIdentifier] != nil { return false }
        if entries.count >= 24, let oldest = entries.keys.first { remove(oldest) }
        var observer: AXObserver?
        guard AXObserverCreate(app.processIdentifier, { _, _, _, _ in }, &observer) == .success,
              let observer else { return false }
        let notifications = [kAXFocusedUIElementChangedNotification, kAXFocusedWindowChangedNotification,
                             kAXValueChangedNotification, kAXSelectedChildrenChangedNotification, kAXLayoutChangedNotification]
        var registered = false
        for event in notifications {
            let name = event as CFString
            let remote = registerRemote?(observer, root, name, nil)
            let result = remote == .success ? remote : AXObserverAddNotification(observer, root, name, nil)
            if result == .success || result == .notificationAlreadyRegistered { registered = true }
        }
        guard registered else { return false }
        CFRunLoopAddSource(CFRunLoopGetMain(), AXObserverGetRunLoopSource(observer), .commonModes)
        entries[app.processIdentifier] = Entry(observer: observer, launchDate: app.launchDate)
        return true
    }

    func clear() {
        for pid in Array(entries.keys) { remove(pid) }
    }

    private func remove(_ pid: pid_t) {
        guard let entry = entries.removeValue(forKey: pid) else { return }
        CFRunLoopRemoveSource(CFRunLoopGetMain(), AXObserverGetRunLoopSource(entry.observer), .commonModes)
    }
}

func attribute(_ element: AXUIElement, _ key: String) -> CFTypeRef? {
    var value: CFTypeRef?
    guard AXUIElementCopyAttributeValue(element, key as CFString, &value) == .success else { return nil }
    return value
}

func activeWindow(_ app: AXUIElement) -> AXUIElement? {
    if let window = attribute(app, kAXFocusedWindowAttribute), CFGetTypeID(window) == AXUIElementGetTypeID() {
        return (window as! AXUIElement)
    }
    return axWindows(app).first
}

func axWindows(_ app: AXUIElement) -> [AXUIElement] {
    var windows: CFArray?
    _ = AXUIElementCopyAttributeValues(app, kAXWindowsAttribute as CFString, 0, 64, &windows)
    return windows as? [AXUIElement] ?? []
}

func observation(_ element: AXUIElement) -> String? {
    for key in ["AXExpanded", "AXSelected", kAXValueAttribute] {
        if let value = attribute(element, key) as? String { return value }
        if let value = attribute(element, key) as? NSNumber { return value.stringValue }
    }
    return nil
}

func availableActions(_ element: AXUIElement) -> [String] {
    var raw: CFArray?
    _ = AXUIElementCopyActionNames(element, &raw)
    return raw as? [String] ?? []
}

func frame(_ element: AXUIElement) -> CGRect? {
    guard let position = attribute(element, kAXPositionAttribute), CFGetTypeID(position) == AXValueGetTypeID(),
          let size = attribute(element, kAXSizeAttribute), CFGetTypeID(size) == AXValueGetTypeID() else { return nil }
    var point = CGPoint.zero
    var dimensions = CGSize.zero
    guard AXValueGetValue(position as! AXValue, .cgPoint, &point), AXValueGetValue(size as! AXValue, .cgSize, &dimensions),
          [point.x, point.y, dimensions.width, dimensions.height].allSatisfy(\.isFinite) else { return nil }
    return CGRect(origin: point, size: dimensions)
}

func isSecure(_ element: AXUIElement, role: String) -> Bool {
    let subrole = attribute(element, kAXSubroleAttribute) as? String
    return role == "AXSecureTextField" || subrole == "AXSecureTextField"
}

// AXUIElement is a retained reference to another process. A worker only reads its
// seed and owns the index until handing it back to the main actor.
struct ComputerAXSeed: @unchecked Sendable {
    let root: AXUIElement
    let origin: CGPoint
}

struct ComputerAXTree: @unchecked Sendable {
    let elements: [AXUIElement]
    let rows: [[String: Any]]
    let exhausted: Bool
}

func buildComputerAXTree(_ seed: ComputerAXSeed, check: () throws -> Void) throws -> ComputerAXTree {
    var elements: [AXUIElement] = []
    var rows: [[String: Any]] = []
    var remaining = 350
    try index(seed.root, origin: seed.origin, level: 0, remaining: &remaining, elements: &elements, rows: &rows, check: check)
    return ComputerAXTree(elements: elements, rows: rows, exhausted: remaining == 0 || rows.count == 250)
}

private func index(
    _ element: AXUIElement, origin: CGPoint, level: Int, remaining: inout Int, elements: inout [AXUIElement],
    rows: inout [[String: Any]], check: () throws -> Void
) throws {
    guard remaining > 0, level <= 12, elements.count < 250 else { return }
    remaining -= 1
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
            try index(child, origin: origin, level: level + 1, remaining: &remaining,
                      elements: &elements, rows: &rows, check: check)
            if remaining == 0 || elements.count >= 250 { break }
        }
    }
}
