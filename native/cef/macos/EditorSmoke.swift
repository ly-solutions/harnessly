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
func smokeMenuKey(_ handle: UnsafeRawPointer, _ character: UInt8, _ keyCode: UInt16, _ shift: Bool) -> Bool {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    if shift {
        // Let AppKit derive the shifted character from the virtual key and the active keyboard layout.
        guard let keyDown = CGEvent(keyboardEventSource: nil, virtualKey: keyCode, keyDown: true) else { return false }
        keyDown.flags = [.maskCommand, .maskShift]
        guard let event = NSEvent(cgEvent: keyDown) else { return false }
        let handled = NSApp.mainMenu?.performKeyEquivalent(with: event) == true
        if !handled {
            let key = event.charactersIgnoringModifiers ?? ""
            let file = NSApp.mainMenu?.items.first { $0.title == "Файл" }?.submenu
            let add = file?.items.first { $0.title == "Добавить пространство…" }
            let line = "AppKit shifted shortcut active=\(NSApp.isActive) keyWindow=\(window.isKeyWindow) key=\(key) flags=\(event.modifierFlags.rawValue) menuKey=\(add?.keyEquivalent ?? "") menuFlags=\(add?.keyEquivalentModifierMask.rawValue ?? 0) enabled=\(add?.isEnabled ?? false)\n"
            FileHandle.standardError.write(Data(line.utf8))
        }
        return handled
    }
    let key = String(UnicodeScalar(character))
    guard let event = NSEvent.keyEvent(with: .keyDown, location: .zero, modifierFlags: .command,
        timestamp: ProcessInfo.processInfo.systemUptime, windowNumber: window.windowNumber,
        context: nil, characters: key, charactersIgnoringModifiers: key, isARepeat: false,
        keyCode: keyCode) else { return false }
    if character == 118 {
        let target = NSApp.target(forAction: NSSelectorFromString("paste:"), to: nil, from: nil)
        let first = window.firstResponder.map { String(describing: type(of: $0)) } ?? "none"
        let action = target.map { String(describing: type(of: $0)) } ?? "none"
        let line = "AppKit Paste active=\(NSApp.isActive) key=\(window.isKeyWindow) main=\(window.isMainWindow) first=\(first) target=\(action)\n"
        FileHandle.standardError.write(Data(line.utf8))
    }
    return NSApp.mainMenu?.performKeyEquivalent(with: event) == true
}

@_cdecl("hl_cef_smoke_window_is_active")
func smokeWindowIsActive(_ handle: UnsafeRawPointer) -> Bool {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    return NSApp.isActive && window.isKeyWindow && window.isMainWindow
}

@_cdecl("hl_cef_smoke_content_origin")
func smokeContentOrigin(_ handle: UnsafeRawPointer, _ x: UnsafeMutablePointer<Double>, _ y: UnsafeMutablePointer<Double>) -> Bool {
    let window = Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
    guard let view = window.contentView, let primary = NSScreen.screens.first else { return false }
    let screenRect = window.convertToScreen(view.convert(view.bounds, to: nil))
    x.pointee = Double(screenRect.minX)
    y.pointee = Double(primary.frame.maxY - screenRect.maxY)
    return true
}
