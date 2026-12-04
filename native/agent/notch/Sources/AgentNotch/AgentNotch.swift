import AppKit
import SwiftUI

@MainActor
final class AgentNotch {
    private let defaults: UserDefaults
    private let enabledKey = "AgentNotchEnabled"
    private var panels: [CGDirectDisplayID: NotchDisplay] = [:]
    private var observers: [(NotificationCenter, NSObjectProtocol)] = []
    private var snapshot = NotchSnapshot()
    private var peek: NotchPeek?
    private var peekTask: Task<Void, Never>?
    private var receivedState = false
    private var refreshTask: Task<Void, Never>?
    private var sessionActive = true
    private var screensAwake = true

    var isEnabled: Bool { defaults.object(forKey: enabledKey) as? Bool ?? true }

    init(defaults: UserDefaults = .standard) {
        self.defaults = defaults
        observe(.default, NSApplication.didChangeScreenParametersNotification)
        let workspace = NSWorkspace.shared.notificationCenter
        observe(workspace, NSWorkspace.activeSpaceDidChangeNotification)
        observe(workspace, NSWorkspace.didActivateApplicationNotification)
        observe(workspace, NSWorkspace.screensDidSleepNotification)
        observe(workspace, NSWorkspace.screensDidWakeNotification)
        observe(workspace, NSWorkspace.sessionDidResignActiveNotification, active: false)
        observe(workspace, NSWorkspace.sessionDidBecomeActiveNotification, active: true)
        refreshDisplays()
    }

    deinit {
        for (center, observer) in observers { center.removeObserver(observer) }
        peekTask?.cancel()
        refreshTask?.cancel()
    }

    func setEnabled(_ enabled: Bool) {
        defaults.set(enabled, forKey: enabledKey)
        if !enabled {
            peek = nil
            peekTask?.cancel()
        }
        refreshDisplays()
    }

    func update(_ next: NotchSnapshot, announce: Bool = true) {
        let newPeek = receivedState && announce && isEnabled ? peekForChange(from: snapshot, to: next) : nil
        receivedState = true
        snapshot = next
        if let newPeek {
            peekTask?.cancel()
            peek = newPeek
            peekTask = Task { [weak self] in
                do { try await Task.sleep(for: .milliseconds(2600)) } catch { return }
                self?.clearPeek()
            }
        } else if peek?.kind == .reply && next.scene != .reply {
            peek = nil
            peekTask?.cancel()
        }
        publish()
    }

    private func clearPeek() {
        guard peek != nil else { return }
        peek = nil
        publish()
    }

    private func publish() {
        for display in panels.values { display.update(snapshot, peek: peek) }
    }

    private func peekForChange(from previous: NotchSnapshot, to next: NotchSnapshot) -> NotchPeek? {
        if let permission = next.permissions.first(where: { !previous.permissions.contains($0) }) {
            return .init(kind: .reply, title: permission.name, subtitle: next.spaceName(permission.id))
        }
        if let agent = next.agents.first(where: { agent in
            agent.needsReply
                && previous.spaces.contains { $0.id == agent.id.workspace && $0.feedReady }
                && !previous.agents.contains { $0.id == agent.id && $0.needsReply }
        }) {
            return .init(kind: .reply, title: "\(agent.name) ждёт ответа", subtitle: next.spaceName(agent.id.workspace))
        }
        if let completion = next.completion, completion != previous.completion,
           abs(completion.date.timeIntervalSinceNow) <= 30 {
            let duration = completion.duration.map { time -> String in
                let seconds = max(0, Int(time))
                return seconds < 60 ? "\(seconds) с" : "\(seconds / 60) мин"
            }
            return .init(kind: .completion, title: "Готово · \(completion.name)",
                         subtitle: duration ?? next.spaceName(completion.id.workspace))
        }
        return nil
    }

    private func observe(_ center: NotificationCenter, _ name: Notification.Name, active: Bool? = nil) {
        let observer = center.addObserver(forName: name, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated {
                guard let self else { return }
                if let active { self.sessionActive = active }
                if name == NSWorkspace.screensDidSleepNotification { self.screensAwake = false }
                if name == NSWorkspace.screensDidWakeNotification { self.screensAwake = true }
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
        guard isEnabled, sessionActive, screensAwake else {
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
            panels[id] = NotchDisplay(geometry: geometry, snapshot: snapshot, peek: peek)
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
    @Published private(set) var peek: NotchPeek?
    @Published private(set) var expanded = false
    @Published private(set) var visible = false

    private let panel = NotchPanel()
    private var localMonitor: Any?
    private var globalMonitor: Any?

    init(geometry: NotchScreen, snapshot: NotchSnapshot, peek: NotchPeek?) {
        self.geometry = geometry
        self.snapshot = snapshot
        self.peek = peek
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
        stopMonitoringOutsideClicks()
        panel.orderOut(nil)
        panel.contentView = nil
    }

    func update(_ next: NotchSnapshot, peek: NotchPeek?) {
        guard next != snapshot || peek != self.peek else { return }
        let motion = peek == self.peek ? NotchStyle.width : (peek != nil ? NotchStyle.open : NotchStyle.fold)
        withAnimation(animation(motion)) {
            snapshot = next
            self.peek = peek
        }
    }

    func toggle() {
        setExpanded(!expanded)
    }

    func openChat(_ target: DesktopChatTarget) {
        guard let url = target.url else { return }
        setExpanded(false)
        NSWorkspace.shared.open(url)
    }

    private func setExpanded(_ next: Bool) {
        guard expanded != next else { return }
        withAnimation(animation(next ? NotchStyle.open : NotchStyle.fold)) { expanded = next }

        if next {
            let mouse: NSEvent.EventTypeMask = [.leftMouseDown, .rightMouseDown, .otherMouseDown]
            globalMonitor = NSEvent.addGlobalMonitorForEvents(matching: mouse) { [weak self] _ in
                MainActor.assumeIsolated { self?.setExpanded(false) }
            }
            localMonitor = NSEvent.addLocalMonitorForEvents(matching: mouse) { [weak self] event in
                MainActor.assumeIsolated {
                    if let self, event.window !== self.panel { self.setExpanded(false) }
                }
                return event
            }
        } else {
            stopMonitoringOutsideClicks()
        }
    }

    private func stopMonitoringOutsideClicks() {
        if let localMonitor { NSEvent.removeMonitor(localMonitor) }
        if let globalMonitor { NSEvent.removeMonitor(globalMonitor) }
        localMonitor = nil
        globalMonitor = nil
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
            peek: display.peek,
            visible: display.visible,
            toggle: display.toggle,
            openChat: display.openChat
        )
    }
}
