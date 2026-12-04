import AppKit
import SwiftUI

@MainActor
final class AgentNotch {
    private let defaults: UserDefaults
    private let enabledKey = "AgentNotchEnabled"
    private var panels: [CGDirectDisplayID: NotchDisplay] = [:]
    private var observers: [(NotificationCenter, NSObjectProtocol)] = []
    private var snapshot = NotchSnapshot()
    private var completionTask: Task<Void, Never>?
    private var refreshTask: Task<Void, Never>?
    private var sessionActive = true

    var isEnabled: Bool { defaults.object(forKey: enabledKey) as? Bool ?? true }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        observe(.default, NSApplication.didChangeScreenParametersNotification)
        let workspace = NSWorkspace.shared.notificationCenter
        observe(workspace, NSWorkspace.activeSpaceDidChangeNotification)
        observe(workspace, NSWorkspace.didActivateApplicationNotification)
        observe(workspace, NSWorkspace.screensDidSleepNotification, active: false)
        observe(workspace, NSWorkspace.screensDidWakeNotification, active: true)
        observe(workspace, NSWorkspace.sessionDidResignActiveNotification, active: false)
        observe(workspace, NSWorkspace.sessionDidBecomeActiveNotification, active: true)
        refreshDisplays()
    }

    deinit {
        for (center, observer) in observers { center.removeObserver(observer) }
        completionTask?.cancel()
        refreshTask?.cancel()
    }

    func setEnabled(_ enabled: Bool) {
        defaults.set(enabled, forKey: enabledKey)
        refreshDisplays()
    }

    func update(_ next: NotchSnapshot) {
        var next = next
        // Future timestamps should not hold the notice open past four seconds.
        let remaining = next.completion.map { max(0, min(4, $0.date.timeIntervalSinceNow + 4)) } ?? 0
        if remaining == 0 { next.completion = nil }
        guard next != snapshot else { return }
        if next.completion != snapshot.completion {
            completionTask?.cancel()
            if remaining > 0 {
                completionTask = Task { [weak self] in
                    do { try await Task.sleep(for: .seconds(remaining)) } catch { return }
                    guard let self else { return }
                    var cleared = self.snapshot
                    cleared.completion = nil
                    self.update(cleared)
                }
            }
        }
        snapshot = next
        for display in panels.values { display.update(next) }
    }

    private func observe(_ center: NotificationCenter, _ name: Notification.Name, active: Bool? = nil) {
        let observer = center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                if let active { self.sessionActive = active }
                self.refreshDisplays()
                // Space-change notifications can arrive during the system's transition.
                if name == NSWorkspace.activeSpaceDidChangeNotification {
                    self.refreshTask?.cancel()
                    self.refreshTask = Task { [weak self] in
                        do { try await Task.sleep(for: .milliseconds(500)) } catch { return }
                        self?.refreshDisplays()
                    }
                }
            }
        }
        observers.append((center, observer))
    }

    private func refreshDisplays() {
        guard isEnabled, sessionActive else {
            for panel in panels.values { panel.hide() }
            panels.removeAll()
            return
        }

        let fullScreen = NotchFullScreen()
        var presented: Set<CGDirectDisplayID> = []
        for screen in NSScreen.screens {
            guard let display = screen.deviceDescription[NSDeviceDescriptionKey("NSScreenNumber")] as? NSNumber else { continue }
            let id = CGDirectDisplayID(display.uint32Value)
            let geometry = NotchScreen(screen)
            guard !fullScreen.covers(geometry) else { continue }
            presented.insert(id)
            if let panel = panels[id], panel.geometry == geometry { continue }
            panels[id]?.hide()
            panels[id] = NotchDisplay(geometry: geometry, snapshot: snapshot)
            panels[id]?.show()
        }

        for id in Set(panels.keys).subtracting(presented) {
            panels.removeValue(forKey: id)?.hide()
        }
    }
}

@MainActor
private final class NotchDisplay: ObservableObject {
    let geometry: NotchScreen
    let metrics: NotchMetrics

    @Published private(set) var snapshot: NotchSnapshot
    @Published private(set) var expanded = false
    @Published private(set) var visible = false

    private let panel = NotchPanel()
    private var foldTask: Task<Void, Never>?

    init(geometry: NotchScreen, snapshot: NotchSnapshot) {
        self.geometry = geometry
        self.snapshot = snapshot
        metrics = NotchMetrics(
            notchWidth: geometry.notch?.width,
            topHeight: geometry.notch?.height ?? 32,
            availableWidth: geometry.frame.width
        )
        panel.host(NotchDisplayView(display: self))
        panel.setFrame(geometry.panelFrame(size: metrics.canvas, topOffset: geometry.notch == nil ? 4 : 0), display: false)
    }

    func show() {
        panel.contentView?.layoutSubtreeIfNeeded()
        withAnimation(animation(NotchStyle.open)) { visible = true }
        panel.orderFrontRegardless()
    }

    func hide() {
        foldTask?.cancel()
        panel.orderOut(nil)
        panel.contentView = nil
    }

    func update(_ next: NotchSnapshot) {
        guard next != snapshot else { return }
        withAnimation(animation(NotchStyle.fold)) { snapshot = next }
    }

    func hovered(_ inside: Bool) {
        guard visible else { return }
        foldTask?.cancel()
        if inside {
            guard !expanded else { return }
            withAnimation(animation(NotchStyle.open)) { expanded = true }
        } else {
            foldTask = Task { [weak self] in
                do { try await Task.sleep(for: .milliseconds(300)) } catch { return }
                guard let self, self.expanded else { return }
                withAnimation(self.animation(NotchStyle.fold)) { self.expanded = false }
            }
        }
    }

    private func animation(_ animation: Animation) -> Animation? {
        NSWorkspace.shared.accessibilityDisplayShouldReduceMotion ? nil : animation
    }
}

private struct NotchDisplayView: View {
    @ObservedObject var display: NotchDisplay

    var body: some View {
        NotchView(
            snapshot: display.snapshot,
            metrics: display.metrics,
            expanded: display.expanded,
            visible: display.visible,
            onHover: display.hovered
        )
    }
}
