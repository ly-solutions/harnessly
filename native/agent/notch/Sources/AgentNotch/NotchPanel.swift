// The panel and notch geometry adapt DynamicNotchKit (MIT).
// https://github.com/MrKai77/DynamicNotchKit/tree/cd0b3e52d537db115ad3a9d89601e0bee8d27
// Copyright (c) 2025 Kai Azim. See LICENSE-DynamicNotchKit.

import AppKit
import SwiftUI

struct NotchScreen: Equatable {
    let frame: CGRect
    let notch: CGRect?

    @MainActor
    init(_ screen: NSScreen) {
        self.init(
            frame: screen.frame,
            left: screen.auxiliaryTopLeftArea,
            right: screen.auxiliaryTopRightArea,
            topInset: screen.safeAreaInsets.top
        )
    }

    init(frame: CGRect, left: CGRect?, right: CGRect?, topInset: CGFloat) {
        self.frame = frame
        if let left, let right, topInset > 0, right.minX > left.maxX {
            notch = CGRect(x: left.maxX, y: frame.maxY - topInset, width: right.minX - left.maxX, height: topInset)
        } else {
            notch = nil
        }
    }

    var centerX: CGFloat { notch?.midX ?? frame.midX }

    func panelFrame(size: CGSize, topOffset: CGFloat) -> CGRect {
        CGRect(x: centerX - size.width / 2, y: frame.maxY - topOffset - size.height, width: size.width, height: size.height)
    }
}

final class NotchPanel: NSPanel {
    init() {
        super.init(contentRect: .zero, styleMask: [.borderless, .nonactivatingPanel], backing: .buffered, defer: false)
        backgroundColor = .clear
        isOpaque = false
        hasShadow = false
        hidesOnDeactivate = false
        isReleasedWhenClosed = false
        isFloatingPanel = true
        level = NSWindow.Level(rawValue: NSWindow.Level.statusBar.rawValue + 1)
        collectionBehavior = [.canJoinAllSpaces, .transient, .fullScreenNone, .ignoresCycle]
        animationBehavior = .none
        sharingType = .none
    }

    func host<Content: View>(_ rootView: Content) {
        let hostingView = NotchHostingView(rootView: rootView)
        hostingView.sizingOptions = []
        hostingView.safeAreaRegions = []
        contentView = hostingView
    }

    var wantsKeyboard = false
    override var canBecomeKey: Bool { wantsKeyboard }
    override var canBecomeMain: Bool { false }
}

private final class NotchHostingView<Content: View>: NSHostingView<Content> {
    override func acceptsFirstMouse(for event: NSEvent?) -> Bool { true }
}

@MainActor
struct NotchFullScreen {
    private let desktopTop: CGFloat
    private let windows: [CGRect]

    init() {
        let desktopTop = NSScreen.screens.first?.frame.maxY ?? 0
        let info = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID)
            as? [[String: Any]] ?? []
        let windows: [CGRect] = info.compactMap { window in
            guard window[kCGWindowLayer as String] as? Int == 0,
                  let bounds = window[kCGWindowBounds as String] as? [String: CGFloat],
                  let x = bounds["X"], let y = bounds["Y"],
                  let width = bounds["Width"], let height = bounds["Height"],
                  width > 0, height > 0 else { return nil }
            return CGRect(x: x, y: y, width: width, height: height)
        }
        self.init(desktopTop: desktopTop, windows: windows)
    }

    init(desktopTop: CGFloat, windows: [CGRect]) {
        self.desktopTop = desktopTop
        self.windows = windows
    }

    func covers(_ screen: NotchScreen) -> Bool {
        let display = CGRect(
            x: screen.frame.minX, y: desktopTop - screen.frame.maxY,
            width: screen.frame.width, height: screen.frame.height
        )
        guard let front = windows.first(where: { $0.intersects(display) }) else { return false }
        let tolerance: CGFloat = 2
        return front.insetBy(dx: -tolerance, dy: -tolerance).contains(display)
    }
}

struct NotchTrackingArea: NSViewRepresentable {
    let onHover: (Bool) -> Void

    func makeNSView(context: Context) -> NotchTrackingView { NotchTrackingView() }

    func updateNSView(_ view: NotchTrackingView, context: Context) { view.onHover = onHover }
}

final class NotchTrackingView: NSView {
    var onHover: (Bool) -> Void = { _ in }
    private var area: NSTrackingArea?

    override func updateTrackingAreas() {
        super.updateTrackingAreas()
        guard area?.rect != bounds else { return }
        if let area { removeTrackingArea(area) }
        let area = NSTrackingArea(rect: bounds, options: [.mouseEnteredAndExited, .activeAlways], owner: self, userInfo: nil)
        addTrackingArea(area)
        self.area = area
    }

    override func layout() {
        super.layout()
        updateTrackingAreas()
    }

    override func hitTest(_ point: NSPoint) -> NSView? { nil }
    override func mouseEntered(with event: NSEvent) { onHover(true) }
    override func mouseExited(with event: NSEvent) { onHover(false) }
}
