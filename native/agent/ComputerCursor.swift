import AppKit
import CryptoKit
import QuartzCore

enum ComputerCursorActivity: String {
    case click
    case type
}

struct ComputerCursorState {
    let workspaceID: String
    let conversationID: String
    let label: String
    let color: NSColor
    let app: String
    let activity: ComputerCursorActivity
}

@MainActor
final class ComputerCursors {
    private struct Cursor {
        let panel: NSPanel
        let root: CALayer
        let pointer: CALayer
        let screenID: CGDirectDisplayID
        let state: ComputerCursorState
        var cleanup: Task<Void, Never>?
    }

    private var cursors: [String: Cursor] = [:]
    var changed: (([ComputerCursorState]) -> Void)?

    var state: [ComputerCursorState] {
        cursors.values.map(\.state).sorted { $0.label < $1.label }
    }

    func show(scope: String, workspace: String, conversation: String, app: String, at point: CGPoint, clicked: Bool) {
        guard let (screen, display, location) = locate(point) else { return }
        let activity: ComputerCursorActivity = clicked ? .click : .type
        let old = cursors[scope]
        old?.cleanup?.cancel()
        var cursor: Cursor
        if let old, old.screenID == display, old.panel.frame == screen.frame {
            let state = ComputerCursorState(workspaceID: workspace, conversationID: conversation,
                                            label: old.state.label, color: old.state.color, app: app, activity: activity)
            cursor = Cursor(panel: old.panel, root: old.root, pointer: old.pointer, screenID: display, state: state)
            animate(cursor, to: location, clicked: clicked)
        } else {
            old?.panel.orderOut(nil)
            cursor = makeCursor(scope: scope, workspace: workspace, conversation: conversation,
                                app: app, screen: screen, display: display, activity: activity)
            cursor.pointer.position = location
            cursor.panel.orderFrontRegardless()
            if clicked { ripple(in: cursor.root, at: location, color: cursor.state.color) }
        }
        cursor.cleanup = Task { [weak self] in
            try? await Task.sleep(nanoseconds: 3_000_000_000)
            guard !Task.isCancelled else { return }
            self?.remove(scope)
        }
        cursors[scope] = cursor
        changed?(state)
    }

    func remove(_ scope: String) {
        guard let cursor = cursors.removeValue(forKey: scope) else { return }
        cursor.cleanup?.cancel()
        cursor.panel.orderOut(nil)
        changed?(state)
    }

    func clear() {
        guard !cursors.isEmpty else { return }
        for cursor in cursors.values {
            cursor.cleanup?.cancel()
            cursor.panel.orderOut(nil)
        }
        cursors.removeAll()
        changed?([])
    }

    private func locate(_ point: CGPoint) -> (NSScreen, CGDirectDisplayID, CGPoint)? {
        for screen in NSScreen.screens {
            guard let number = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else { continue }
            let display = number.uint32Value
            let bounds = CGDisplayBounds(display)
            guard bounds.contains(point), bounds.width > 0, bounds.height > 0 else { continue }
            let location = CGPoint(x: (point.x - bounds.minX) * screen.frame.width / bounds.width,
                                   y: (bounds.maxY - point.y) * screen.frame.height / bounds.height)
            return (screen, display, location)
        }
        return nil
    }

    private func makeCursor(scope: String, workspace: String, conversation: String, app: String,
                            screen: NSScreen, display: CGDirectDisplayID, activity: ComputerCursorActivity) -> Cursor {
        let bounds = CGRect(origin: .zero, size: screen.frame.size)
        let panel = NSPanel(contentRect: screen.frame, styleMask: [.borderless, .nonactivatingPanel],
                            backing: .buffered, defer: false)
        panel.setFrame(screen.frame, display: false)
        panel.backgroundColor = .clear
        panel.isOpaque = false
        panel.hasShadow = false
        panel.ignoresMouseEvents = true
        panel.hidesOnDeactivate = false
        panel.isReleasedWhenClosed = false
        panel.level = .screenSaver
        panel.collectionBehavior = [.canJoinAllSpaces, .stationary, .fullScreenAuxiliary, .ignoresCycle]
        panel.sharingType = .none

        let view = NSView(frame: bounds)
        let root = CALayer()
        root.frame = bounds
        view.layer = root
        view.wantsLayer = true
        panel.contentView = view

        let hash = Array(SHA256.hash(data: Data(scope.utf8)))
        let hue = CGFloat(Int(hash[0]) * 256 + Int(hash[1])) / 65_536
        let color = NSColor(calibratedHue: hue, saturation: 0.75, brightness: 1, alpha: 1)
        let label = "Agent \(String(format: "%02X%02X", hash[2], hash[3]))"
        let pointer = CALayer()
        pointer.bounds = CGRect(x: 0, y: -44, width: 104, height: 45)
        pointer.anchorPoint = CGPoint(x: 0, y: 44.0 / 45)
        pointer.contentsScale = screen.backingScaleFactor
        root.addSublayer(pointer)

        let arrow = CAShapeLayer()
        arrow.bounds = CGRect(x: 0, y: -25, width: 22, height: 27)
        arrow.position = CGPoint(x: 11, y: -11.5)
        let shape = CGMutablePath()
        shape.move(to: .zero)
        shape.addLines(between: [CGPoint(x: 2, y: -21), CGPoint(x: 7, y: -16), CGPoint(x: 12, y: -23),
                                 CGPoint(x: 16, y: -20), CGPoint(x: 12, y: -13), CGPoint(x: 20, y: -13)])
        shape.closeSubpath()
        arrow.path = shape
        arrow.fillColor = NSColor.white.cgColor
        arrow.strokeColor = NSColor.black.cgColor
        arrow.lineWidth = 1.5
        arrow.lineJoin = .round
        arrow.shadowColor = color.cgColor
        arrow.shadowRadius = 9
        arrow.shadowOpacity = 0.85
        arrow.shadowOffset = .zero
        pointer.addSublayer(arrow)

        let pill = CALayer()
        pill.frame = CGRect(x: 16, y: -42, width: 96, height: 22)
        pill.backgroundColor = NSColor(white: 0.08, alpha: 0.96).cgColor
        pill.cornerRadius = 11
        pointer.addSublayer(pill)

        let dot = CALayer()
        dot.frame = CGRect(x: 9, y: 8, width: 6, height: 6)
        dot.backgroundColor = color.cgColor
        dot.cornerRadius = 3
        pill.addSublayer(dot)

        let title = CATextLayer()
        title.frame = CGRect(x: 18, y: 3, width: 72, height: 16)
        title.alignmentMode = .center
        title.contentsScale = screen.backingScaleFactor
        title.string = NSAttributedString(string: label, attributes: [
            .font: NSFont.monospacedSystemFont(ofSize: 11, weight: .semibold),
            .foregroundColor: NSColor.white,
        ])
        pill.addSublayer(title)

        let state = ComputerCursorState(workspaceID: workspace, conversationID: conversation,
                                        label: label, color: color, app: app, activity: activity)
        return Cursor(panel: panel, root: root, pointer: pointer, screenID: display, state: state)
    }

    private func animate(_ cursor: Cursor, to point: CGPoint, clicked: Bool) {
        let pointer = cursor.pointer
        let start = pointer.presentation()?.position ?? pointer.position
        let distance = hypot(point.x - start.x, point.y - start.y)
        if distance >= 2 {
            let path = CGMutablePath()
            path.move(to: start)
            path.addQuadCurve(to: point, control: CGPoint(x: (start.x + point.x) / 2,
                                                           y: (start.y + point.y) / 2 + min(60, distance * 0.16)))
            let duration = min(0.35, max(0.12, distance / 1_800))
            CATransaction.begin()
            CATransaction.setDisableActions(true)
            pointer.position = point
            CATransaction.commit()
            let movement = CAKeyframeAnimation(keyPath: "position")
            movement.path = path
            movement.calculationMode = .paced
            movement.duration = duration
            pointer.add(movement, forKey: "move")

            let trail = CAShapeLayer()
            trail.path = path
            trail.fillColor = nil
            trail.strokeColor = cursor.state.color.withAlphaComponent(0.46).cgColor
            trail.lineCap = .round
            trail.lineWidth = 2.5
            cursor.root.insertSublayer(trail, below: pointer)
            fade(trail, duration: 0.5)
        }
        if clicked { ripple(in: cursor.root, at: point, color: cursor.state.color) }
    }

    private func ripple(in root: CALayer, at point: CGPoint, color: NSColor) {
        let wave = CAShapeLayer()
        wave.bounds = CGRect(x: 0, y: 0, width: 40, height: 40)
        wave.position = point
        wave.path = CGPath(ellipseIn: wave.bounds.insetBy(dx: 2, dy: 2), transform: nil)
        wave.fillColor = nil
        wave.strokeColor = color.cgColor
        wave.lineWidth = 2.5
        root.addSublayer(wave)
        let expand = CABasicAnimation(keyPath: "transform.scale")
        expand.fromValue = 0.15
        expand.toValue = 1
        expand.duration = 0.42
        wave.add(expand, forKey: "expand")
        fade(wave, duration: 0.42)
    }

    private func fade(_ layer: CALayer, duration: CFTimeInterval) {
        let opacity = CABasicAnimation(keyPath: "opacity")
        opacity.fromValue = 1
        opacity.toValue = 0
        opacity.duration = duration
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        CATransaction.setCompletionBlock { layer.removeFromSuperlayer() }
        layer.opacity = 0
        layer.add(opacity, forKey: "fade")
        CATransaction.commit()
    }
}
