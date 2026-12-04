import AppKit
import Carbon.HIToolbox

struct NotchShortcut: Codable, Equatable {
    static let standard = NotchShortcut(keyCode: UInt32(kVK_ANSI_N), modifiers: UInt32(optionKey | cmdKey), key: "N")

    let keyCode: UInt32
    let modifiers: UInt32
    let key: String

    var title: String {
        [(controlKey, "⌃"), (optionKey, "⌥"), (shiftKey, "⇧"), (cmdKey, "⌘")]
            .filter { modifiers & UInt32($0.0) != 0 }
            .map(\.1).joined() + key
    }

    @MainActor
    static func recording(_ event: NSEvent) -> NotchShortcut? {
        let flags = event.modifierFlags
        guard !flags.intersection([.command, .option, .control]).isEmpty else { return nil }
        let keys = [UInt16(kVK_Space): "Пробел", UInt16(kVK_Return): "↩", UInt16(kVK_Delete): "⌫",
                    UInt16(kVK_Escape): "Esc", UInt16(kVK_Tab): "⇥"]
        guard let key = keys[event.keyCode] ?? event.charactersIgnoringModifiers?.uppercased(),
              !key.isEmpty, key.unicodeScalars.count <= 8,
              !key.unicodeScalars.contains(where: CharacterSet.controlCharacters.contains)
        else { return nil }
        let keysByFlag: [(NSEvent.ModifierFlags, UInt32)] = [
            (.control, UInt32(controlKey)), (.option, UInt32(optionKey)),
            (.shift, UInt32(shiftKey)), (.command, UInt32(cmdKey))
        ]
        let modifiers: UInt32 = keysByFlag.reduce(0) { result, pair in
            flags.contains(pair.0) ? result | pair.1 : result
        }
        return NotchShortcut(keyCode: UInt32(event.keyCode), modifiers: modifiers, key: key)
    }
}

@MainActor
final class NotchShortcutRecorder: NSTextField {
    private(set) var shortcut: NotchShortcut

    init(_ shortcut: NotchShortcut) {
        self.shortcut = shortcut
        super.init(frame: NSRect(x: 0, y: 0, width: 265, height: 27))
        stringValue = shortcut.title
        alignment = .center
        isEditable = false
        isSelectable = false
        setAccessibilityLabel("Сочетание клавиш чёлки")
    }

    required init?(coder: NSCoder) { return nil }
    override var acceptsFirstResponder: Bool { true }

    override func mouseDown(with event: NSEvent) {
        window?.makeFirstResponder(self)
    }

    override func keyDown(with event: NSEvent) {
        if !record(event) { super.keyDown(with: event) }
    }

    override func performKeyEquivalent(with event: NSEvent) -> Bool {
        if window?.firstResponder === self, record(event) { return true }
        return super.performKeyEquivalent(with: event)
    }

    private func record(_ event: NSEvent) -> Bool {
        guard let shortcut = NotchShortcut.recording(event) else { return false }
        self.shortcut = shortcut
        stringValue = shortcut.title
        return true
    }
}
