import AppKit

private let startupViewID = NSUserInterfaceItemIdentifier("ru.harnessly.desktop.startup")

private final class StartupView: NSView {
    let workspace: Bool

    init(frame: NSRect, workspace: Bool) {
        self.workspace = workspace
        super.init(frame: frame)
        identifier = startupViewID
        autoresizingMask = [.width, .height]
    }

    required init?(coder: NSCoder) { nil }

    override var isOpaque: Bool { true }

    override func draw(_ dirtyRect: NSRect) {
        NSColor(srgbRed: 0.076, green: 0.082, blue: 0.106, alpha: 1).setFill()
        NSBezierPath(rect: bounds).fill()
        let icon: NSImage? = NSApplication.shared.applicationIconImage
        if workspace {
            let width = min(248, bounds.width / 3)
            NSColor(srgbRed: 0.096, green: 0.104, blue: 0.132, alpha: 1).setFill()
            NSBezierPath(rect: NSRect(x: 0, y: 0, width: width, height: bounds.height)).fill()
            icon?.draw(in: NSRect(x: 20, y: bounds.maxY - 57, width: 36, height: 36))
            NSColor(srgbRed: 0.15, green: 0.16, blue: 0.19, alpha: 1).setFill()
            for (index, fraction) in [0.76, 0.58, 0.66, 0.45].enumerated() {
                let item = NSRect(x: 20, y: bounds.maxY - 93 - CGFloat(index) * 28,
                                  width: (width - 40) * CGFloat(fraction), height: 8)
                NSBezierPath(roundedRect: item, xRadius: 4, yRadius: 4).fill()
            }
        } else {
            icon?.draw(in: NSRect(x: bounds.midX - 36, y: bounds.midY - 36, width: 72, height: 72))
        }
    }
}

private func window(_ handle: UnsafeRawPointer) -> NSWindow {
    Unmanaged<NSWindow>.fromOpaque(handle).takeUnretainedValue()
}

@_cdecl("hl_cef_restore_window_geometry")
func restoreWindowGeometry(_ handle: UnsafeRawPointer, _ label: UnsafePointer<CChar>) {
    let window = window(handle)
    // The Winit window adopted after CEF init has already restored its frame.
    guard window.frameAutosaveName.isEmpty else { return }
    let name = String(cString: label)
    window.setFrameUsingName(name)
    window.setFrameAutosaveName(name)
}

@_cdecl("hl_cef_startup_prepare")
func prepareStartupWindow(_ handle: UnsafeRawPointer, _ label: UnsafePointer<CChar>, _ workspace: Bool) {
    restoreWindowGeometry(handle, label)
    let window = window(handle)
    guard let content = window.contentView else { return }
    let view = StartupView(frame: content.bounds, workspace: workspace)
    content.addSubview(view, positioned: .above, relativeTo: nil)
    view.displayIfNeeded()
}

@_cdecl("hl_cef_startup_raise")
func raiseStartupView(_ handle: UnsafeRawPointer) -> Bool {
    guard let content = window(handle).contentView,
          let view = content.subviews.first(where: { $0.identifier == startupViewID }) else { return false }
    view.removeFromSuperviewWithoutNeedingDisplay()
    content.addSubview(view, positioned: .above, relativeTo: nil)
    return true
}

@_cdecl("hl_cef_startup_finish")
func finishStartupView(_ handle: UnsafeRawPointer) {
    window(handle).contentView?.subviews.first { $0.identifier == startupViewID }?.removeFromSuperview()
}

@_cdecl("hl_cef_activate_workspace_window")
func activateWorkspaceWindow(_ handle: UnsafeRawPointer) {
    let target = window(handle)
    let app = NSApplication.shared
    guard !app.isActive else { return }
    let bundle = Bundle.main.bundleURL
    guard bundle.pathExtension == "app" else { return }

    // AppKit activation is cooperative. The system browser can still own the
    // foreground after sign-in. Ask Launch Services to foreground this running
    // copy, as it would when the person opens Harnessly from the Dock.
    let configuration = NSWorkspace.OpenConfiguration()
    configuration.activates = true
    configuration.createsNewApplicationInstance = false
    configuration.allowsRunningApplicationSubstitution = false
    configuration.promptsUserIfNeeded = false
    let number = target.windowNumber
    NSWorkspace.shared.openApplication(at: bundle, configuration: configuration) { running, error in
        if let error {
            NSLog("Could not activate the workspace window: %@", error.localizedDescription)
            return
        }
        guard running?.processIdentifier == ProcessInfo.processInfo.processIdentifier else { return }
        DispatchQueue.main.async {
            let app = NSApplication.shared
            if let target = app.window(withWindowNumber: number), target.isVisible {
                target.makeKeyAndOrderFront(nil)
            }
        }
    }
}
