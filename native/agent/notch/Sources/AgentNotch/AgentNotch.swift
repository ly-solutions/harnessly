import AppKit
import SwiftUI

@MainActor
final class AgentNotch {
    private let defaults: UserDefaults
    private let stopComputerUse: () -> Void
    private let updateAction: (NotchUpdateAction, String) -> Void
    private let desktopDecision: NotchDesktopDecisionHandler
    private let answer: NotchAnswerHandler
    private let attach: NotchDropHandler
    private let enabledKey = "AgentNotchEnabled"
    private var panels: [CGDirectDisplayID: NotchDisplay] = [:]
    private var observers: [(NotificationCenter, NSObjectProtocol)] = []
    private var snapshot = NotchSnapshot()
    private var peek: NotchPeek?
    private var peekTask: Task<Void, Never>?
    private var heldPeek = false
    private var dropGeneration = UUID()
    private var receivedState = false
    private var refreshTask: Task<Void, Never>?
    private var requestExpiryTask: Task<Void, Never>?
    private var desktopResponses: [NotchDesktopRequest.ID: NotchDesktopRequest] = [:]
    private var sessionActive = true
    private var screensAwake = true
    private var questionAttempts: [NotchQuestion.ID: QuestionAttempt] = [:]

    private struct QuestionAttempt {
        let answers: [NotchItemAnswer]
        let operation: UUID
        var status: NotchAnswerStatus
    }

    var isEnabled: Bool { defaults.object(forKey: enabledKey) as? Bool ?? true }
    #if SWIFT_PACKAGE
    var replyWindowForTesting: NSWindow? {
        panels.values.first { $0.peek?.kind == .reply }?.panel
    }
    var hasDisplayPanel: Bool { !panels.isEmpty }
    var hasPresentedDetail: Bool { panels.values.contains(where: \.hasDetail) }
    #endif

    init(
        defaults: UserDefaults = .standard,
        stopComputerUse: @escaping () -> Void,
        updateAction: @escaping (NotchUpdateAction, String) -> Void,
        answer: @escaping NotchAnswerHandler,
        desktopDecision: @escaping NotchDesktopDecisionHandler,
        attach: @escaping NotchDropHandler
    ) {
        self.defaults = defaults
        self.stopComputerUse = stopComputerUse
        self.updateAction = updateAction
        self.desktopDecision = desktopDecision
        self.attach = attach
        self.answer = answer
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
        requestExpiryTask?.cancel()
    }

    func setEnabled(_ enabled: Bool) {
        defaults.set(enabled, forKey: enabledKey)
        if !enabled {
            cancelFileDrop()
            peek = nil
            heldPeek = false
            peekTask?.cancel()
        }
        refreshDisplays()
    }

    func toggleFromKeyboard() {
        guard isEnabled, sessionActive, screensAwake else { return }
        let opened = panels.values.filter(\.hasDetail)
        if !opened.isEmpty {
            for panel in opened { panel.dismissFromKeyboard() }
            return
        }
        let cursor = NSEvent.mouseLocation
        let main = NSScreen.main?.frame
        let display = panels.values.first { $0.geometry.frame.contains(cursor) }
            ?? panels.values.first { $0.geometry.frame == main }
            ?? panels.values.first
        display?.showFromKeyboard(visibleSnapshot.latestWaitingSurface)
    }

    func update(_ update: NotchSnapshot, announce: Bool = true) {
        var next = update
        if let version = next.update?.version, defaults.string(forKey: "AgentNotchDismissedUpdate") == version {
            next.update = nil
        }
        let newPeek = receivedState && announce && isEnabled && !heldPeek ? peekForChange(from: snapshot, to: next) : nil
        let requestsChanged = snapshot.desktopRequests != next.desktopRequests
        receivedState = true
        let open = Set(next.agents.compactMap { $0.question?.id })
        questionAttempts = questionAttempts.filter { open.contains($0.key) || $0.value.status == .sending }
        next.answers = questionAttempts.mapValues(\.status)
        next.fileDrop = snapshot.fileDrop
        snapshot = next
        if requestsChanged { scheduleRequestExpiry() }
        if let newPeek {
            peekTask?.cancel()
            peek = newPeek
            peekTask = Task { [weak self] in
                do { try await Task.sleep(for: .milliseconds(2600)) } catch { return }
                self?.clearPeek()
            }
        } else if let peek, peek.kind == .reply,
                  (next.waitingCount == 0 || peek.agentID.map { id in
                      !next.agents.contains { $0.id == id && (heldPeek ? $0.question != nil : $0.needsReply) }
                  } == true)
        {
            self.peek = nil
            heldPeek = false
            peekTask?.cancel()
        }
        publish()
    }

    private func receiveFileDrop(_ provider: NSItemProvider) -> Bool {
        guard snapshot.fileDrop?.attaching != true else { return false }
        cancelFileDrop()
        let generation = UUID()
        dropGeneration = generation
        snapshot.fileDrop = .loading
        publish()
        NotchDropFiles.load(provider) { [weak self] file in
            guard let self, self.dropGeneration == generation else {
                if let file { NotchDropFiles.remove(file) }
                return
            }
            self.snapshot.fileDrop = file.map(NotchDropState.ready) ?? .failed(nil)
            self.publish()
        }
        return true
    }

    private func attachFileDrop(_ target: NotchDropTarget) {
        guard snapshot.dropTargets.contains(where: { $0.target == target.target && $0.deviceID == target.deviceID }),
              snapshot.fileDrop?.attaching != true, let file = snapshot.fileDrop?.file
        else { return }
        if case .ready = snapshot.fileDrop { NotchDropFiles.expire(file) }
        snapshot.fileDrop = .attaching(file)
        publish()
        attach(file, target) { [weak self] accepted in
            Task { @MainActor in
                guard let self, self.snapshot.fileDrop?.file == file else { return }
                self.snapshot.fileDrop = accepted ? nil : .failed(file)
                self.publish()
            }
        }
    }

    private func cancelFileDrop() {
        guard let state = snapshot.fileDrop, !state.attaching else { return }
        dropGeneration = UUID()
        snapshot.fileDrop = nil
        if case .ready(let file) = state { NotchDropFiles.remove(file) }
        publish()
    }

    private func answerQuestion(_ question: NotchQuestion, _ answers: [NotchItemAnswer]) {
        guard snapshot.agents.contains(where: { $0.question == question }), question.accepts(answers) else { return }
        let previous = questionAttempts[question.id]
        guard previous?.status != .sending, previous?.status != .accepted else { return }
        let operation = previous?.answers == answers ? previous?.operation ?? UUID() : UUID()
        questionAttempts[question.id] = .init(answers: answers, operation: operation, status: .sending)
        snapshot.answers[question.id] = .sending
        publish()
        answer(question, answers, operation) { [weak self] accepted in
            Task { @MainActor in
                self?.finishQuestion(question.id, operation: operation, accepted: accepted)
            }
        }
    }

    private func finishQuestion(_ id: NotchQuestion.ID, operation: UUID, accepted: Bool) {
        guard var attempt = questionAttempts[id], attempt.operation == operation else { return }
        if snapshot.agents.contains(where: { $0.question?.id == id }) {
            attempt.status = accepted ? .accepted : .unconfirmed
            questionAttempts[id] = attempt
            snapshot.answers[id] = attempt.status
        } else {
            questionAttempts[id] = nil
            snapshot.answers[id] = nil
        }
        if accepted && peek?.agentID == id.target { clearPeek() }
        publish()
    }

    private func holdPeek() {
        guard peek?.kind == .reply else { return }
        heldPeek = true
        peekTask?.cancel()
    }

    private func performUpdate(_ action: NotchUpdateAction, version: String) {
        guard snapshot.update?.version == version else { return }
        if action == .dismiss {
            defaults.set(version, forKey: "AgentNotchDismissedUpdate")
            snapshot.update = nil
            publish()
        }
        updateAction(action, version)
    }

    private func clearPeek() {
        guard peek != nil else { return }
        peek = nil
        heldPeek = false
        peekTask?.cancel()
        publish()
    }

    private func publish() {
        let visible = visibleSnapshot
        for display in panels.values { display.update(visible, peek: peek) }
    }

    private var visibleSnapshot: NotchSnapshot {
        var visible = snapshot
        let now = Date()
        visible.desktopRequests = snapshot.desktopRequests.compactMap { request in
            let current = desktopResponses[request.id] ?? request
            return current.status != .handled && request.expiresAt > now ? current : nil
        }
        return visible
    }

    private func scheduleRequestExpiry() {
        requestExpiryTask?.cancel()
        let now = Date()
        desktopResponses = desktopResponses.filter { $0.value.expiresAt > now }
        let deadlines = snapshot.desktopRequests.map(\.expiresAt) + desktopResponses.values.map(\.expiresAt)
        guard let next = deadlines.filter({ $0 > now }).min() else { return }
        requestExpiryTask = Task { [weak self] in
            do { try await Task.sleep(for: .seconds(next.timeIntervalSince(now))) } catch { return }
            self?.scheduleRequestExpiry()
            self?.publish()
        }
    }

    private func decide(_ request: NotchDesktopRequest, _ decision: NotchDesktopDecision) {
        guard var current = visibleSnapshot.desktopRequests.first(where: { $0.id == request.id }),
              current.status != .submitting
        else { return }
        current.status = .submitting
        desktopResponses[request.id] = current
        publish()
        desktopDecision(current, decision) { [weak self] accepted in
            Task { @MainActor in
                guard let self, var response = self.desktopResponses[request.id] else { return }
                response.status = accepted ? .handled : .failed
                self.desktopResponses[request.id] = response
                self.publish()
            }
        }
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
            return .init(kind: .reply, title: agent.name, subtitle: "", agentID: agent.id)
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
        if let item = next.inbox.first(where: { item in
            item.at > Int64(Date().addingTimeInterval(-45).timeIntervalSince1970 * 1000)
                && previous.spaces.contains { $0.id == item.workspaceID && $0.feedReady }
                && !previous.inbox.contains { $0.id == item.id && $0.workspaceID == item.workspaceID }
        }) {
            return .init(kind: .inbox, title: item.title, subtitle: item.text ?? "", item: item)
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
            panels[id] = NotchDisplay(
                geometry: geometry, snapshot: visibleSnapshot, peek: peek, stopComputerUse: stopComputerUse,
                updateAction: { [weak self] action, version in self?.performUpdate(action, version: version) },
                desktopDecision: { [weak self] request, decision in self?.decide(request, decision) },
                answerQuestion: { [weak self] question, answers in self?.answerQuestion(question, answers) },
                holdPeek: { [weak self] in self?.holdPeek() },
                dismissPeek: { [weak self] in self?.clearPeek() },
                receiveFileDrop: { [weak self] provider in self?.receiveFileDrop(provider) ?? false },
                attachFileDrop: { [weak self] target in self?.attachFileDrop(target) },
                cancelFileDrop: { [weak self] in self?.cancelFileDrop() }
            )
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
    @Published private(set) var surface: NotchSurface?
    @Published private(set) var leftIndex = 0
    @Published private(set) var rightIndex = 0
    @Published private(set) var visible = false

    fileprivate let panel = NotchPanel()
    private let stopComputer: () -> Void
    let updateAction: (NotchUpdateAction, String) -> Void
    let desktopDecision: (NotchDesktopRequest, NotchDesktopDecision) -> Void
    let answerQuestion: (NotchQuestion, [NotchItemAnswer]) -> Void
    private let holdPeek: () -> Void
    private let dismissPeek: () -> Void
    private let receiveFileDrop: (NSItemProvider) -> Bool
    let attachFileDrop: (NotchDropTarget) -> Void
    private let cancelFileDrop: () -> Void
    private var pinned = false
    private var editingPeek = false
    private var hoverTask: Task<Void, Never>?
    private var closeTask: Task<Void, Never>?
    private var localMonitor: Any?
    private var globalMonitor: Any?
    private var lastSwipe = Date.distantPast
    private var scroll = CGPoint.zero

    var left: NotchWidget? { widget(snapshot.leftWidgets, at: leftIndex) }
    var right: NotchWidget? { widget(snapshot.rightWidgets, at: rightIndex) }
    var hasDetail: Bool { surface != nil || editingPeek }

    init(
        geometry: NotchScreen, snapshot: NotchSnapshot, peek: NotchPeek?, stopComputerUse: @escaping () -> Void,
        updateAction: @escaping (NotchUpdateAction, String) -> Void,
        desktopDecision: @escaping (NotchDesktopRequest, NotchDesktopDecision) -> Void,
        answerQuestion: @escaping (NotchQuestion, [NotchItemAnswer]) -> Void,
        holdPeek: @escaping () -> Void,
        dismissPeek: @escaping () -> Void,
        receiveFileDrop: @escaping (NSItemProvider) -> Bool,
        attachFileDrop: @escaping (NotchDropTarget) -> Void,
        cancelFileDrop: @escaping () -> Void
    ) {
        self.geometry = geometry
        self.snapshot = snapshot
        self.peek = peek
        self.stopComputer = stopComputerUse
        self.updateAction = updateAction
        self.desktopDecision = desktopDecision
        self.answerQuestion = answerQuestion
        self.holdPeek = holdPeek
        self.dismissPeek = dismissPeek
        self.receiveFileDrop = receiveFileDrop
        self.attachFileDrop = attachFileDrop
        self.cancelFileDrop = cancelFileDrop
        metrics = NotchMetrics(
            notchWidth: geometry.notch?.width, topHeight: geometry.notch?.height ?? 32,
            availableWidth: geometry.frame.width
        )
        panel.host(NotchDisplayView(display: self))
        panel.setFrame(geometry.panelFrame(size: metrics.canvas, topOffset: geometry.notch == nil ? 4 : 0), display: false)
    }

    func show() {
        panel.contentView?.layoutSubtreeIfNeeded()
        withAnimation(animation(NotchStyle.open)) { visible = true }
        panel.orderFrontRegardless()
        let mask: NSEvent.EventTypeMask = [.leftMouseDown, .rightMouseDown, .otherMouseDown, .scrollWheel, .keyDown]
        localMonitor = NSEvent.addLocalMonitorForEvents(matching: mask) { [weak self] event in
            let handled = MainActor.assumeIsolated { self?.handle(event) ?? false }
            return handled ? nil : event
        }
    }

    func hide() {
        hoverTask?.cancel()
        closeTask?.cancel()
        if let localMonitor { NSEvent.removeMonitor(localMonitor) }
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
        if editingPeek, peek == nil { close() }
        if case .chat(let id) = surface, !next.agents.contains(where: { $0.id == id }) {
            open(.widget(.agents), pin: pinned)
        }
        if case .request(let id) = surface, !next.desktopRequests.contains(where: { $0.id == id }) {
            close()
        }
        if surface == .fileDrop, next.fileDrop == nil { close() }
    }

    func showFromKeyboard(_ surface: NotchSurface) { open(surface, pin: true) }
    func dismissFromKeyboard() { close() }

    func dropFile(_ providers: [NSItemProvider]) -> Bool {
        guard providers.count == 1, let provider = providers.first, receiveFileDrop(provider) else { return false }
        open(.fileDrop, pin: true)
        return true
    }

    func hoverZone(_ zone: NotchZone) {
        closeTask?.cancel()
        hoverTask?.cancel()
        guard visible, !pinned, let widget = widget(for: zone) else { return }
        let delay = surface == nil ? 180 : 60
        hoverTask = Task { [weak self] in
            do { try await Task.sleep(for: .milliseconds(delay)) } catch { return }
            self?.open(.widget(widget), pin: false)
        }
    }

    func hoverIsland(_ inside: Bool) {
        closeTask?.cancel()
        guard !inside else { return }
        hoverTask?.cancel()
        guard !pinned else { return }
        closeTask = Task { [weak self] in
            do { try await Task.sleep(for: .milliseconds(350)) } catch { return }
            self?.close()
        }
    }

    func pin(_ zone: NotchZone) {
        if let widget = widget(for: zone) {
            open(.widget(widget), pin: true)
        }
    }

    func select(_ agent: NotchAgent) {
        if NSEvent.modifierFlags.contains(.command), let target = agent.target {
            openChat(target)
        } else {
            open(.chat(agent.id), pin: true)
        }
    }

    func openChat(_ target: DesktopChatTarget) {
        guard let url = target.url else { return }
        close()
        NSWorkspace.shared.open(url)
    }

    func openDraft(_ target: DesktopChatTarget, _ draft: NotchGateDraft) {
        guard let url = target.url(draft: draft) else { return }
        close()
        NSWorkspace.shared.open(url)
    }

    func openLink(_ url: URL) {
        guard url.scheme == "https", url.host != nil, url.user == nil, url.password == nil else { return }
        close()
        NSWorkspace.shared.open(url)
    }

    func stopComputerUse() {
        close()
        stopComputer()
    }

    func back() { open(.widget(.agents), pin: true) }

    private func open(_ next: NotchSurface, pin: Bool) {
        closeTask?.cancel()
        hoverTask?.cancel()
        pinned = pinned || pin
        if pinned, !panel.wantsKeyboard {
            panel.wantsKeyboard = true
            panel.makeKey()
        }
        withAnimation(animation(NotchStyle.open)) { surface = next }
        monitorOutsideClicks()
    }

    private func monitorOutsideClicks() {
        guard globalMonitor == nil else { return }
        let mouse: NSEvent.EventTypeMask = [.leftMouseDown, .rightMouseDown, .otherMouseDown]
        globalMonitor = NSEvent.addGlobalMonitorForEvents(matching: mouse) { [weak self] _ in
            MainActor.assumeIsolated { self?.close() }
        }
    }

    private func close() {
        closeTask?.cancel()
        hoverTask?.cancel()
        pinned = false
        if panel.isKeyWindow { panel.resignKey() }
        panel.wantsKeyboard = false
        if editingPeek {
            editingPeek = false
            if peek != nil { dismissPeek() }
        }
        stopMonitoringOutsideClicks()
        guard let presented = surface else { return }
        withAnimation(animation(NotchStyle.fold)) { surface = nil }
        if presented == .fileDrop { cancelFileDrop() }
    }

    private func handle(_ event: NSEvent) -> Bool {
        guard event.window === panel else {
            if [.leftMouseDown, .rightMouseDown, .otherMouseDown].contains(event.type) { close() }
            return false
        }
        if event.type == .keyDown, event.keyCode == 53 {
            close()
            return true
        }
        if event.type == .keyDown, event.keyCode == 9,
           event.modifierFlags.intersection([.command, .shift, .control, .option]) == .command,
           let editor = panel.firstResponder as? NSTextView, editor.isFieldEditor
        {
            editor.paste(nil)
            return true
        }
        if event.type == .leftMouseDown, surface == nil, !editingPeek,
           let id = peek?.agentID, snapshot.agents.contains(where: { $0.id == id && $0.question != nil }),
           event.locationInWindow.y < metrics.canvas.height - metrics.topHeight - 2
        {
            editingPeek = true
            pinned = true
            holdPeek()
            panel.wantsKeyboard = true
            panel.makeKey()
            monitorOutsideClicks()
        }
        guard event.type == .scrollWheel, event.hasPreciseScrollingDeltas, event.momentumPhase.isEmpty else { return false }
        if event.phase == .began { scroll = .zero }
        scroll.x += event.scrollingDeltaX
        scroll.y += event.scrollingDeltaY
        guard Date().timeIntervalSince(lastSwipe) > 0.4 else { return false }
        let point = event.locationInWindow
        let inHeader = point.y >= metrics.canvas.height - metrics.topHeight - 2
        let offset = point.x - metrics.canvas.width / 2
        if abs(scroll.x) >= 15, abs(scroll.x) > abs(scroll.y) {
            if case .chat = surface, scroll.x > 0 {
                back()
            } else if inHeader, abs(offset) > metrics.centerWidth / 2 {
                cycle(left: offset < 0, forward: scroll.x > 0)
            } else {
                return false
            }
        } else if inHeader, abs(scroll.y) >= 15, abs(scroll.y) >= abs(scroll.x) {
            if scroll.y > 0 { open(.widget(.agents), pin: true) }
            else { close() }
        } else {
            return false
        }
        lastSwipe = .now
        scroll = .zero
        return true
    }

    private func cycle(left isLeft: Bool, forward: Bool) {
        let options = isLeft ? snapshot.leftWidgets : snapshot.rightWidgets
        guard options.count > 1 else { return }
        let index = isLeft ? leftIndex : rightIndex
        let next = (index + (forward ? 1 : options.count - 1)) % options.count
        withAnimation(animation(NotchStyle.width)) {
            if isLeft { leftIndex = next } else { rightIndex = next }
        }
        if surface != nil { open(.widget(options[next]), pin: pinned) }
    }

    private func widget(for zone: NotchZone) -> NotchWidget? {
        switch zone {
        case .left: left
        case .center: .agents
        case .right: right
        }
    }

    private func widget(_ options: [NotchWidget], at index: Int) -> NotchWidget? {
        options.isEmpty ? nil : options[index % options.count]
    }

    private func stopMonitoringOutsideClicks() {
        if let globalMonitor { NSEvent.removeMonitor(globalMonitor) }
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
            snapshot: display.snapshot, metrics: display.metrics, surface: display.surface,
            left: display.left, right: display.right, peek: display.peek, visible: display.visible,
            hoverZone: display.hoverZone, hoverIsland: display.hoverIsland, pin: display.pin,
            select: display.select, back: display.back, openChat: display.openChat, openDraft: display.openDraft,
            stopComputerUse: display.stopComputerUse, openLink: display.openLink,
            updateAction: display.updateAction, canUpdate: display.snapshot.update != nil,
            desktopDecision: display.desktopDecision, answerQuestion: display.answerQuestion,
            dropFile: display.dropFile, attachFileDrop: display.attachFileDrop, cancelFileDrop: display.dismissFromKeyboard
        )
    }
}
