import AppKit

@_cdecl("hl_cef_smoke_clipboard")
func smokeClipboard(_ text: UnsafePointer<CChar>, _ write: Bool) -> Bool {
    let pasteboard = NSPasteboard.general
    let value = String(cString: text)
    if write {
        pasteboard.clearContents()
        return pasteboard.setString(value, forType: .string)
    }
    return pasteboard.string(forType: .string) == value
}

@_cdecl("hl_cef_smoke_menu_key")
func smokeMenuKey(_ handle: UnsafeRawPointer, _ character: UInt8, _ keyCode: UInt16) -> Bool {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    let key = String(UnicodeScalar(character))
    guard let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: .command,
        timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
        context: nil, characters: key, charactersIgnoringModifiers: key, isARepeat: false,
        keyCode: keyCode) else { return false }
    return NSApp.mainMenu?.performKeyEquivalent(with: event) == true
}

@_cdecl("hl_cef_smoke_right_click")
func smokeRightClick(_ handle: UnsafeRawPointer, _ x: Double, _ y: Double) -> Bool {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    for kind in [NSEvent.EventType.rightMouseDown, .rightMouseUp] {
        guard let event = NSEvent.mouseEvent(with: kind, location: NSPoint(x: x, y: y), modifierFlags: [],
            timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
            context: nil, eventNumber: 0, clickCount: 1, pressure: kind == .rightMouseDown ? 1 : 0) else {
            return false
        }
        NSApp.postEvent(event, atStart: false)
    }
    return true
}
