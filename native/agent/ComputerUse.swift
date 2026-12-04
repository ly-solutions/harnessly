import AppKit
import ApplicationServices
import Darwin
import ScreenCaptureKit

private struct ComputerRequest {
    let workspace: String
    let machine: String
    let conversation: String
    let tool: String
    let arguments: [String: Any]
    let deadline: DispatchTime
    let generation: UInt64

    var scope: String {
        [workspace, machine, conversation].map { "\($0.utf8.count):\($0)" }.joined()
    }

    init?(data: Data, deadline: DispatchTime, generation: UInt64) {
        guard let call = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any],
              let workspace = call["workspaceId"] as? String,
              let conversation = call["conversationId"] as? String,
              let tool = call["name"] as? String,
              let arguments = call["arguments"] as? [String: Any] else { return nil }
        self.init(workspace: workspace, machine: call["machineId"] as? String ?? "", conversation: conversation,
                  tool: tool, arguments: arguments, deadline: deadline, generation: generation)
    }

    private init(workspace: String, machine: String, conversation: String, tool: String, arguments: [String: Any],
                 deadline: DispatchTime, generation: UInt64) {
        self.workspace = workspace
        self.machine = machine
        self.conversation = conversation
        self.tool = tool
        self.arguments = arguments
        self.deadline = deadline
        self.generation = generation
    }

    func using(_ tool: String, _ arguments: [String: Any]) -> ComputerRequest {
        ComputerRequest(workspace: workspace, machine: machine, conversation: conversation, tool: tool,
                        arguments: arguments, deadline: deadline, generation: generation)
    }
}

private struct IndexedSnapshot {
    let id: String
    let bundle: String
    let pid: pid_t
    let launched: Date?
    let axWindow: AXUIElement?
    let document: String?
    let windowID: CGWindowID?
    let bounds: CGRect?
    let elements: [AXUIElement]
    let labels: [(index: Int, name: String)]
    let expiry: DispatchTime

    var target: ComputerWindow { ComputerWindow(pid: pid, window: windowID) }
}

@MainActor
final class ComputerUse {
    static let shared = ComputerUse()

    private var snapshots: [String: IndexedSnapshot] = [:]
    private var axReads: [String: Task<ComputerAXTree, Error>] = [:]
    private var targetUpdates: [pid_t: UInt64] = [:]
    private var active = true
    private var locked = false
    private var activeScopes: Set<String> = []
    private var cancellation: UInt64 = 0
    private var observers: [NSObjectProtocol] = []
    private var inputMonitor: Any?
    private let shield = ScreenShield()
    private let scheduler = ComputerScheduler()
    private let cursors = ComputerCursors()
    private let grounder = ComputerGrounder()
    private let skyLight = ComputerSkyLight()
    private let axObservers = ComputerAXObservers()
    private var approval: ComputerApproval?

    var cursorState: [ComputerCursorState] { cursors.state }
    var cursorStateDidChange: (([ComputerCursorState]) -> Void)? {
        get { cursors.changed }
        set { cursors.changed = newValue }
    }

    var shieldEnabled = false

    func observeSession() {
        AXUIElementSetMessagingTimeout(AXUIElementCreateSystemWide(), 0.1)
        let session = NSWorkspace.shared.notificationCenter
        observers.append(session.addObserver(forName: NSWorkspace.sessionDidResignActiveNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.active = false
                self.cancel()
            }
        })
        observers.append(session.addObserver(forName: NSWorkspace.willSleepNotification, object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.active = false
                self.cancel()
            }
        })
        for name in [NSWorkspace.sessionDidBecomeActiveNotification, NSWorkspace.didWakeNotification] {
            observers.append(session.addObserver(forName: name, object: nil, queue: .main) { _ in
                Task { @MainActor in self.active = true }
            })
        }
        let distributed = DistributedNotificationCenter.default()
        observers.append(distributed.addObserver(forName: Notification.Name("com.apple.screenIsLocked"), object: nil, queue: .main) { _ in
            Task { @MainActor in
                self.locked = true
                self.cancel()
            }
        })
        observers.append(distributed.addObserver(forName: Notification.Name("com.apple.screenIsUnlocked"), object: nil, queue: .main) { _ in
            Task { @MainActor in self.locked = false }
        })
        observers.append(NotificationCenter.default.addObserver(forName: NSApplication.didChangeScreenParametersNotification,
                                                                object: nil, queue: .main) { _ in
            Task { @MainActor in self.cursors.clear() }
        })
        inputMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown, .otherMouseDown, .keyDown, .scrollWheel]) { event in
            guard event.cgEvent?.getIntegerValueField(.eventSourceUserData) != ScreenShield.syntheticEvent else { return }
            Task { @MainActor in self.humanInput() }
        }
    }

    func cancel() {
        invalidate()
        shield.close()
    }

    private func invalidate() {
        cancellation &+= 1
        snapshots.removeAll()
        targetUpdates.removeAll()
        for read in axReads.values { read.cancel() }
        axObservers.clear()
        scheduler.reset()
        cursors.clear()
        approval?.close()
    }

    private func humanInput() {
        scheduler.interruptForeground()
        guard let pid = NSWorkspace.shared.frontmostApplication?.processIdentifier else { return }
        targetUpdates[pid, default: 0] &+= 1
        for owner in scheduler.release(pid: pid) {
            cursors.remove(owner)
        }
        snapshots = snapshots.filter { $0.value.pid != pid }
    }

    private func ready(_ request: ComputerRequest) throws {
        guard .now() < request.deadline else {
            throw ComputerRefusal("ui_unavailable", "Computer use deadline expired")
        }
        guard request.workspace.withCString({ hl_agent_can_dispatch($0, false, request.generation) }) else {
            throw ComputerRefusal("needs_permission", "Computer use was paused or revoked")
        }
        let session = CGSessionCopyCurrentDictionary() as? [String: Any]
        guard active && !locked, session?[kCGSessionOnConsoleKey as String] as? Bool == true,
              session?[kCGSessionLoginDoneKey as String] as? Bool == true,
              session?["CGSSessionScreenIsLocked"] as? Bool != true else {
            throw ComputerRefusal("ui_unavailable", "This Mac is locked or the user session is inactive")
        }
    }

    private var requestedCaptureAccess = false
    private var requestedAccessibility = false

    private func requestSystemAccessOnUse() {
        if !AXIsProcessTrusted() && !requestedAccessibility {
            requestedAccessibility = true
            let options = [kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String: true]
            _ = AXIsProcessTrustedWithOptions(options as CFDictionary)
        }
        if !CGPreflightScreenCaptureAccess() && !requestedCaptureAccess {
            requestedCaptureAccess = true
            _ = CGRequestScreenCaptureAccess()
        }
    }

    fileprivate func run(_ request: ComputerRequest) async -> Data {
        guard activeScopes.count < 16, activeScopes.insert(request.scope).inserted else {
            return refused("ui_unavailable", "Another computer call is in progress for this session, or the Mac is busy")
        }
        defer { activeScopes.remove(request.scope) }
        let epoch = cancellation
        let check = {
            guard self.cancellation == epoch else {
                throw ComputerRefusal("ui_unavailable", "Computer use stopped during this call")
            }
            try self.ready(request)
        }
        do {
            try check()
            // The workspace grant is checked above. Listing app metadata and
            // handling leases do not access the screen or synthesize input.
            let needsSystemAccess = !["computer_list_apps", "computer_acquire", "computer_release"].contains(request.tool)
            if needsSystemAccess {
                requestSystemAccessOnUse()
                guard AXIsProcessTrusted(), CGPreflightScreenCaptureAccess() else {
                    throw ComputerRefusal("needs_permission", "Grant Accessibility and Screen Recording to Harnessly Agent in macOS")
                }
            }
            if shieldEnabled && needsSystemAccess {
                try shield.open(scope: request.scope) { [weak self] in
                    self?.invalidate()
                    AgentMenu.stopFromShield()
                }
            }
            let content: [[String: Any]]
            switch request.tool {
            case "computer_list_apps":
                let apps = NSWorkspace.shared.runningApplications.compactMap { app -> [String: Any]? in
                    guard app.activationPolicy == .regular, let bundle = app.bundleIdentifier,
                          protected(app: bundle, name: app.localizedName) == false else { return nil }
                    return ["app": bundle, "name": app.localizedName ?? bundle, "pid": app.processIdentifier]
                }
                content = [text(apps)]
            case "computer_snapshot":
                content = try await snapshot(request, check: check)
            case "computer_zoom":
                content = try await zoom(request)
            case "computer_ground":
                content = try await ground(request, check: check)
            case "computer_batch":
                content = try await batch(request, check: check)
            case "computer_shortcuts":
                content = try await shortcut(request, check: check)
            case "computer_click", "computer_type":
                content = try await interact(request, check: check)
            case "computer_acquire":
                let snap = try checkedSnapshot(request)
                try reserve(snap, for: request)
                content = [text(["held": true, "expires_in_seconds": ComputerScheduler.leaseSeconds])]
            case "computer_release":
                scheduler.release(for: request.scope)
                cursors.remove(request.scope)
                content = [text(["released": true])]
            default:
                throw ComputerRefusal("invalid_request", "Unknown computer tool")
            }
            do {
                try check()
            } catch {
                if ["computer_click", "computer_type", "computer_batch", "computer_shortcuts"].contains(request.tool) {
                    throw ComputerRefusal("outcome_unknown", "Input may have been applied before the interruption")
                }
                throw error
            }
            return try JSONSerialization.data(withJSONObject: [
                "version": HLAgentXPCVersion, "result": ["content": content],
            ])
        } catch let refusal as ComputerRefusal {
            return refused(refusal.code, refusal.reason)
        } catch {
            return refused("ui_unavailable", "The requested Mac window is unavailable")
        }
    }

    private func snapshot(_ request: ComputerRequest, check: () throws -> Void) async throws -> [[String: Any]] {
        let bundleHint = request.arguments["app"] as? String
        let requestedWindow: CGWindowID?
        let running: [NSRunningApplication]
        if let target = request.arguments["target"] {
            guard let target = target as? [String: Any],
                  let pid: pid_t = integer(target["pid"]), pid > 0,
                  let window: CGWindowID = integer(target["window_id"]), window > 0 else {
                throw ComputerRefusal("invalid_request", "Provide a valid target PID and window ID")
            }
            requestedWindow = window
            running = NSRunningApplication(processIdentifier: pid).map { [$0] } ?? []
        } else if let bundleHint, !bundleHint.isEmpty {
            requestedWindow = nil
            running = NSRunningApplication.runningApplications(withBundleIdentifier: bundleHint)
        } else {
            throw ComputerRefusal("invalid_request", "Provide an app bundle identifier or a target window")
        }
        guard let app = running.first, app.activationPolicy == .regular,
              let bundle = app.bundleIdentifier, bundleHint == nil || bundleHint == bundle else {
            throw ComputerRefusal("target_closed", "The requested app is unavailable")
        }
        guard !protected(app: bundle, name: app.localizedName) else {
            throw ComputerRefusal("needs_permission", "That app is protected from computer use")
        }
        let mode = request.arguments["mode"] as? String ?? "som"
        guard ["som", "ax", "vision"].contains(mode) else {
            throw ComputerRefusal("invalid_request", "Unknown snapshot mode")
        }
        let pid = app.processIdentifier
        let revision = targetUpdates[pid, default: 0]
        let ax = AXUIElementCreateApplication(pid)
        AXUIElementSetMessagingTimeout(ax, 0.1)
        if mode != "vision", axObservers.observe(app, root: ax) {
            try await Task.sleep(nanoseconds: 250_000_000)
        }
        try check()
        let windows = try await availableWindows(pid: pid)
        try check()
        var axWindow = activeWindow(ax)
        let scWindow: SCWindow?
        if let requestedWindow {
            guard let window = windows.first(where: { $0.windowID == requestedWindow }) else {
                throw ComputerRefusal("target_closed", "The target window is unavailable")
            }
            scWindow = window
            let candidates = axWindows(ax).filter { element in frame(element).map { matches($0, window.frame) } ?? false }
            axWindow = candidates.count == 1 ? candidates.first : nil
        } else {
            let expected = axWindow.flatMap(frame)
            let candidates = windows.filter { window in expected.map { matches(window.frame, $0) } ?? true }
            guard candidates.count < 2 else {
                let targets = candidates.prefix(12).map { "\(pid)/\($0.windowID)" }.joined(separator: ", ")
                throw ComputerRefusal("ui_unavailable", "ambiguous_window_target: choose target pid/window_id from \(targets)")
            }
            scWindow = candidates.first
        }
        let expectedBounds = axWindow.flatMap(frame)
        let document = axWindow.flatMap { attribute($0, "AXDocument") as? String }
        try check()
        let bounds = scWindow?.frame ?? expectedBounds
        let tree: ComputerAXTree
        if mode != "vision", let axWindow {
            let seed = ComputerAXSeed(root: axWindow, origin: bounds?.origin ?? .zero)
            let workspace = request.workspace
            let generation = request.generation
            let deadline = request.deadline
            let read = Task.detached(priority: .userInitiated) {
                try buildComputerAXTree(seed) {
                    guard !Task.isCancelled, DispatchTime.now() < deadline else {
                        throw ComputerRefusal("ui_unavailable", "The Accessibility read was interrupted")
                    }
                    guard workspace.withCString({ hl_agent_can_dispatch($0, false, generation) }) else {
                        throw ComputerRefusal("needs_permission", "Computer use was paused or revoked")
                    }
                }
            }
            axReads[request.scope] = read
            defer { axReads.removeValue(forKey: request.scope) }
            tree = try await read.value
        } else {
            tree = ComputerAXTree(elements: [], rows: [], exhausted: false)
        }
        try check()
        let rows = tree.rows
        guard axWindow != nil || scWindow != nil else { throw ComputerRefusal("target_closed", "The app has no available window") }
        let id = UUID().uuidString
        var info: [String: Any] = ["snapshot": id, "app": bundle, "elements": rows, "mode": mode,
                                   "frontmost": app.isActive, "content_is_untrusted": true]
        if let scWindow { info["target"] = ["pid": Int(pid), "window_id": Int(scWindow.windowID)] }
        if mode != "vision" {
            info["degraded"] = tree.exhausted || !rows.contains { row in
                (row["actions"] as? [String])?.contains(kAXPressAction) == true
                    || ["AXTextField", "AXTextArea", "AXComboBox"].contains(row["role"] as? String ?? "")
            }
        }
        if let bounds {
            info["window"] = ["width": bounds.width, "height": bounds.height]
        }
        var image: [String: Any]?
        if mode != "ax" {
            guard let scWindow else { throw ComputerRefusal("ui_unavailable", "No capturable window matches the active document") }
            let frame = try await captureComputerWindow(scWindow)
            try check()
            info["image"] = ["width": frame.width, "height": frame.height]
            image = try screenshotContent(frame, marks: mode == "som" ? rows : [], window: scWindow.frame.size)
        }
        try check()
        guard targetUpdates[pid, default: 0] == revision else {
            throw ComputerRefusal("stale_document", "Input reached the app during capture")
        }
        if let axWindow {
            let stillOpen = axWindows(ax).contains { CFEqual($0, axWindow) }
                || activeWindow(ax).map { CFEqual($0, axWindow) } == true
            guard stillOpen, attribute(axWindow, "AXDocument") as? String == document,
                  expectedBounds.map({ old in frame(axWindow).map { matches($0, old) } ?? false }) ?? true else {
                throw ComputerRefusal("stale_document", "The window changed during capture")
            }
        }
        snapshots = snapshots.filter { $0.value.expiry > .now() }
        if snapshots.count >= 64, let oldest = snapshots.min(by: { $0.value.expiry < $1.value.expiry })?.key {
            snapshots.removeValue(forKey: oldest)
        }
        let labels: [(Int, String)] = rows.compactMap { row in
            guard let index = row["id"] as? Int, let name = row["name"] as? String, !name.isEmpty,
                  let actions = row["actions"] as? [String], actions.contains(kAXPressAction) else { return nil }
            return (index, name)
        }
        snapshots[request.scope] = IndexedSnapshot(id: id, bundle: bundle, pid: pid, launched: app.launchDate,
                                                    axWindow: axWindow, document: document, windowID: scWindow?.windowID,
                                                    bounds: bounds, elements: tree.elements, labels: labels,
                                                    expiry: .now() + .seconds(90))
        return [text(info)] + (image.map { [$0] } ?? [])
    }

    private func checkedSnapshot(_ request: ComputerRequest) throws -> IndexedSnapshot {
        guard let snap = snapshots[request.scope], request.arguments["snapshot"] as? String == snap.id,
              .now() < snap.expiry else { throw ComputerRefusal("stale_document", "Take a fresh snapshot") }
        guard let target = NSRunningApplication(processIdentifier: snap.pid), target.bundleIdentifier == snap.bundle,
              target.launchDate == snap.launched, !protected(app: snap.bundle, name: target.localizedName) else {
            throw ComputerRefusal("target_closed", "The snapshot app is closed")
        }
        if let id = snap.windowID, let bounds = snap.bounds,
           !windowIsCurrent(id, pid: snap.pid, bounds: bounds) {
            throw ComputerRefusal("stale_document", "The target window closed, moved, or changed size")
        }
        if let window = snap.axWindow {
            guard attribute(window, kAXRoleAttribute) as? String == kAXWindowRole,
                  attribute(window, "AXDocument") as? String == snap.document else {
                throw ComputerRefusal("stale_document", "The document in the target window changed")
            }
        }
        try ready(request)
        return snap
    }

    private func zoom(_ request: ComputerRequest) async throws -> [[String: Any]] {
        let snap = try checkedSnapshot(request)
        guard let window = try await availableWindows(pid: snap.pid).first(where: { $0.windowID == snap.windowID }) else {
            throw ComputerRefusal("target_closed", "The snapshot window is closed")
        }
        guard let x = scalar(request.arguments["x"]), let y = scalar(request.arguments["y"]),
              let width = scalar(request.arguments["width"]), let height = scalar(request.arguments["height"]),
              width > 0, height > 0, x >= 0, y >= 0, x + width <= window.frame.width, y + height <= window.frame.height else {
            throw ComputerRefusal("invalid_request", "The crop must fit within the captured window")
        }
        let crop = CGRect(x: x, y: y, width: width, height: height)
        guard let bounds = snap.bounds, matches(bounds, window.frame) else {
            throw ComputerRefusal("stale_document", "The window moved or changed size")
        }
        let image = try await captureComputerWindow(window, crop: crop)
        _ = try checkedSnapshot(request)
        return [try screenshotContent(image, marks: [], window: crop.size)]
    }

    private func ground(_ request: ComputerRequest, check: () throws -> Void) async throws -> [[String: Any]] {
        let snap = try checkedSnapshot(request)
        guard let query = (request.arguments["element_description"] as? String)?.trimmingCharacters(in: .whitespacesAndNewlines),
              !query.isEmpty, query.utf8.count <= 512 else {
            throw ComputerRefusal("invalid_request", "Describe the visible target element in up to 512 UTF-8 bytes")
        }
        let exact = snap.labels.filter { $0.name.compare(query, options: [.caseInsensitive, .diacriticInsensitive]) == .orderedSame }
        if exact.count == 1, let match = exact.first {
            return [text(["snapshot": snap.id, "source": "ax", "element": match.index])]
        }

        guard grounder.local != nil || grounder.remote != nil else {
            return [text(["snapshot": snap.id, "escalation": "vision_zoom", "reason": "No model configured for this Mac"])]
        }
        guard let window = try await availableWindows(pid: snap.pid).first(where: { $0.windowID == snap.windowID }),
              let bounds = snap.bounds, matches(bounds, window.frame) else {
            throw ComputerRefusal("stale_document", "Take a fresh vision or som snapshot of the target window")
        }
        let area = CGRect(origin: .zero, size: bounds.size)
        let base = try await captureComputerWindow(window)
        func verify() throws {
            try check()
            _ = try checkedSnapshot(request)
        }
        func timeout(_ limit: Double) -> Double {
            let now = DispatchTime.now().uptimeNanoseconds
            let deadline = request.deadline.uptimeNanoseconds
            return deadline > now ? min(limit, Double(deadline - now) / 1e9) : 0
        }
        func result(_ point: CGPoint, in region: CGRect, source: String) -> [[String: Any]] {
            let x = min(area.maxX.nextDown, region.minX + point.x * region.width)
            let y = min(area.maxY.nextDown, region.minY + point.y * region.height)
            return [text(["snapshot": snap.id, "source": source, "x": x, "y": y, "verification": "Check the target before clicking"])]
        }
        try verify()
        var suggestedCrop: CGRect?
        // A small first frame keeps the local model within the MCP call's deadline.
        // The second pass reads the chosen area at the window's native density.
        let localPixels = 230_400.0
        if let local = grounder.local, let jpeg = try? groundingJPEG(base, maxPixels: localPixels),
           let point = await grounder.locate(query, jpeg: jpeg, endpoint: local, timeout: timeout(30)) {
            try verify()
            let width = min(area.width, max(48, area.width / 4))
            let height = min(area.height, max(48, area.height / 4))
            let crop = CGRect(x: max(0, min(area.width - width, point.x * area.width - width / 2)),
                              y: max(0, min(area.height - height, point.y * area.height - height / 2)),
                              width: width, height: height)
            suggestedCrop = crop
            if let zoomed = try? await captureComputerWindow(window, crop: crop),
               let cropped = try? groundingJPEG(zoomed, maxPixels: localPixels, expand: true) {
                try verify()
                if let refined = await grounder.locate(query, jpeg: cropped, endpoint: local, timeout: timeout(18)),
                   (0.03...0.97).contains(refined.x), (0.03...0.97).contains(refined.y) {
                    try verify()
                    return result(refined, in: crop, source: "local_grounder")
                }
            }
        }
        try verify()
        if let remote = grounder.remote, let jpeg = try? groundingJPEG(base, maxPixels: 2_000_000),
           let point = await grounder.locate(query, jpeg: jpeg, endpoint: remote, timeout: timeout(18)) {
            try verify()
            return result(point, in: area, source: "remote_grounder")
        }
        try verify()
        var fallback: [String: Any] = ["snapshot": snap.id, "escalation": "vision_zoom",
                                       "reason": "The grounding model did not return a reliable candidate"]
        if let crop = suggestedCrop {
            fallback["crop"] = ["x": crop.minX, "y": crop.minY, "width": crop.width, "height": crop.height]
        }
        return [text(fallback)]
    }

    private struct BatchStep {
        let label: String
        let verifies: String
        let value: String?

        init?(_ raw: [String: Any]) {
            guard let label = raw["element_description"] as? String, !label.isEmpty, label.utf8.count <= 512,
                  let verifies = raw["verify_text"] as? String, !verifies.isEmpty, verifies.utf8.count <= 512 else { return nil }
            if raw["text"] != nil {
                guard let value = raw["text"] as? String, value.utf16.count <= 8_192 else { return nil }
                self.value = value
            } else {
                self.value = nil
            }
            self.label = label
            self.verifies = verifies
        }
    }

    private func batch(_ request: ComputerRequest, check: @escaping () throws -> Void) async throws -> [[String: Any]] {
        guard let actions = request.arguments["steps"] as? [[String: Any]], !actions.isEmpty, actions.count <= 8 else {
            throw ComputerRefusal("invalid_request", "Provide between one and eight steps")
        }
        let steps = actions.compactMap(BatchStep.init)
        guard steps.count == actions.count else {
            throw ComputerRefusal("invalid_request", "Each step needs an exact element label and the expected AX text")
        }
        let original = try checkedSnapshot(request)
        guard let id = original.windowID else {
            throw ComputerRefusal("ui_unavailable", "A batch needs one stable target window")
        }
        try reserve(original, for: request)
        let observation = request.using("computer_snapshot", [
            "target": ["pid": Int(original.pid), "window_id": Int(id)], "mode": "ax",
        ])
        func read() async throws -> (String, [[String: Any]]) {
            let content = try await snapshot(observation, check: check)
            guard let string = content.first?["text"] as? String,
                  let data = try? JSONSerialization.jsonObject(with: Data(string.utf8)) as? [String: Any],
                  let id = data["snapshot"] as? String, let rows = data["elements"] as? [[String: Any]] else {
                throw ComputerRefusal("ui_unavailable", "The batch could not read the target's Accessibility tree")
            }
            return (id, rows)
        }

        var (token, rows) = try await read()
        var outcomes: [[String: Any]] = []
        for (index, step) in steps.enumerated() {
            func expectedStateIsPresent() -> Bool {
                rows.contains { row in row["name"] as? String == step.verifies || row["value"] as? String == step.verifies }
            }
            if expectedStateIsPresent() {
                outcomes.append(["step": index + 1, "effect": "confirmed", "already_satisfied": true])
                continue
            }
            do {
                let matches = rows.filter { row in
                    let name = row["name"] as? String
                    let role = row["role"] as? String
                    if step.value == nil {
                        return name == step.label && (row["actions"] as? [String])?.contains(kAXPressAction) == true
                    }
                    return (name == step.label || role == step.label) && ["AXTextArea", "AXTextField", "AXComboBox"].contains(role ?? "")
                }
                guard matches.count == 1, let element = matches.first?["id"] as? Int else {
                    throw ComputerRefusal("stale_document", "The step's target is unavailable or ambiguous")
                }
                var args: [String: Any] = ["snapshot": token, "element": element]
                args["text"] = step.value
                let tool = step.value == nil ? "computer_click" : "computer_type"
                _ = try await interact(request.using(tool, args), check: check)
                // Observation may lag behind a dispatched AX action. Retry the observation only.
                var verified = false
                for _ in 0..<3 {
                    (token, rows) = try await read()
                    verified = expectedStateIsPresent()
                    if verified { break }
                    try await Task.sleep(nanoseconds: 80_000_000)
                }
                outcomes.append(["step": index + 1, "effect": verified ? "confirmed" : "unverifiable"])
                if !verified { break }
            } catch let refusal as ComputerRefusal {
                outcomes.append(["step": index + 1, "effect": "unverifiable", "error": refusal.code, "reason": refusal.reason])
                break
            }
        }
        let completed = outcomes.filter { $0["effect"] as? String == "confirmed" }.count
        return [text(["confirmed_steps": completed, "total_steps": steps.count, "outcomes": outcomes])]
    }

    private func shortcut(_ request: ComputerRequest, check: () throws -> Void) async throws -> [[String: Any]] {
        let configured = ProcessInfo.processInfo.environment["HARNESSLY_COMPUTER_SHORTCUTS"] ?? ""
        let allowed = Set(configured.split(whereSeparator: \.isNewline).map {
            $0.trimmingCharacters(in: .whitespaces)
        }.filter { !$0.isEmpty && !$0.hasPrefix("-") && $0.utf8.count <= 256 })
        guard request.arguments["name"] != nil else { return [text(["allowed_shortcuts": allowed.sorted()])] }
        guard let name = request.arguments["name"] as? String, allowed.contains(name) else {
            throw ComputerRefusal("needs_permission", "This shortcut is not enabled on the Mac")
        }
        try await askApproval(request, app: "Shortcuts · " + name, foreground: false, important: true, check: check)
        try check()
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/shortcuts")
        process.arguments = ["run", name]
        process.standardOutput = FileHandle.nullDevice
        process.standardError = FileHandle.nullDevice
        try process.run()
        do {
            while process.isRunning {
                try check()
                try await Task.sleep(nanoseconds: 80_000_000)
            }
            try check()
        } catch {
            if process.isRunning { process.terminate() }
            throw ComputerRefusal("outcome_unknown", "The shortcut may have started before computer use stopped")
        }
        guard process.terminationStatus == 0 else {
            throw ComputerRefusal("outcome_unknown", "The shortcut reported a failure and may have applied part of its workflow")
        }
        return [text(["shortcut": name, "effect": "confirmed", "verification": "The Shortcuts executable returned success"])]
    }

    private func reserve(_ snap: IndexedSnapshot, for request: ComputerRequest) throws {
        guard scheduler.reserve(snap.target, for: request.scope) else {
            throw ComputerRefusal("ui_unavailable", "Another computer session holds this window. Wait for its lease to expire.")
        }
    }

    private func interact(_ request: ComputerRequest, check: @escaping () throws -> Void) async throws -> [[String: Any]] {
        let snap = try checkedSnapshot(request)
        let mode = request.arguments["delivery_mode"] as? String ?? "background"
        guard ["background", "foreground"].contains(mode) else {
            throw ComputerRefusal("invalid_request", "Unknown input delivery mode")
        }
        let interaction = try interaction(request, snapshot: snap)
        let sensitive = criticalLabel(interaction, snapshot: snap)
        let validate = {
            try check()
            _ = try self.checkedSnapshot(request)
            guard self.criticalLabel(interaction, snapshot: snap) == sensitive else {
                throw ComputerRefusal("stale_document", "The action changed while awaiting control")
            }
        }
        switch mode {
        case "background":
            if sensitive != nil {
                try await askApproval(request, app: snap.bundle, foreground: false, important: true, check: validate)
            }
            return try apply(request, interaction, to: snap, foreground: false, check: validate)
        default:
            return try await scheduler.withForeground(check: check) { checkSeat in
                try validate()
                try await self.askApproval(request, app: snap.bundle, foreground: true,
                                           important: sensitive != nil, check: checkSeat)
                try validate()
                try checkSeat()
                try self.reserve(snap, for: request)
                try await self.bringForward(snap, check: checkSeat)
                return try self.apply(request, interaction, to: snap, foreground: true) {
                    try checkSeat()
                    try validate()
                }
            }
        }
    }

    private func askApproval(_ request: ComputerRequest, app: String, foreground: Bool,
                             important: Bool, check: () throws -> Void) async throws {
        guard !shieldEnabled else {
            throw ComputerRefusal("needs_permission", "This action needs local confirmation. The Mac cannot show the confirmation now.")
        }
        while approval != nil {
            try check()
            try await Task.sleep(nanoseconds: 80_000_000)
        }
        try check()
        let prompt = ComputerApproval(app: app, session: String(request.conversation.suffix(12)),
                                      foreground: foreground, important: important)
        approval = prompt
        defer {
            prompt.close()
            approval = nil
        }
        prompt.show()
        while prompt.decision == nil {
            try check()
            try await Task.sleep(nanoseconds: 80_000_000)
        }
        try check()
        guard prompt.decision == true else {
            throw ComputerRefusal("needs_permission", "The person declined the action")
        }
    }

    private func bringForward(_ snap: IndexedSnapshot, check: () throws -> Void) async throws {
        try check()
        guard let app = NSRunningApplication(processIdentifier: snap.pid) else {
            throw ComputerRefusal("target_closed", "The target app is closed")
        }
        if !app.isActive { _ = app.activate(options: []) }
        if let window = snap.axWindow, availableActions(window).contains(kAXRaiseAction) {
            _ = AXUIElementPerformAction(window, kAXRaiseAction as CFString)
        }
        for _ in 0..<20 {
            try check()
            if NSWorkspace.shared.frontmostApplication?.processIdentifier == snap.pid { return }
            try await Task.sleep(nanoseconds: 25_000_000)
        }
        throw ComputerRefusal("ui_unavailable", "The target app did not come forward")
    }

    private struct Interaction {
        let element: AXUIElement?
        let point: CGPoint?
        let clicked: Bool
    }

    private func interaction(_ request: ComputerRequest, snapshot snap: IndexedSnapshot) throws -> Interaction {
        let element: AXUIElement?
        if let index: Int = integer(request.arguments["element"]) {
            guard index > 0, index <= snap.elements.count else {
                throw ComputerRefusal("stale_document", "The element is absent from the snapshot")
            }
            element = snap.elements[index - 1]
        } else if request.arguments["element"] != nil {
            throw ComputerRefusal("invalid_request", "Provide a positive element index")
        } else {
            element = nil
        }
        if let element {
            guard let role = attribute(element, kAXRoleAttribute) as? String, !isSecure(element, role: role),
                  elementBelongsTo(element, snapshot: snap) else {
                throw ComputerRefusal("needs_permission", "The selected element is inaccessible or protected")
            }
        }

        let clicked = request.tool == "computer_click"
        let point: CGPoint?
        if let element {
            point = frame(element).map { CGPoint(x: $0.midX, y: $0.midY) }
        } else {
            guard clicked, let x = scalar(request.arguments["x"]), let y = scalar(request.arguments["y"]),
                  let bounds = snap.bounds, x >= 0, y >= 0, x < bounds.width, y < bounds.height else {
                throw ComputerRefusal("invalid_request", "Provide an indexed element or a point inside the window")
            }
            point = CGPoint(x: bounds.minX + x, y: bounds.minY + y)
        }

        return Interaction(element: element, point: point, clicked: clicked)
    }

    private func criticalLabel(_ interaction: Interaction, snapshot: IndexedSnapshot) -> String? {
        guard interaction.clicked else { return nil }
        var element = interaction.element
        if element == nil, let point = interaction.point {
            let app = AXUIElementCreateApplication(snapshot.pid)
            _ = AXUIElementCopyElementAtPosition(app, Float(point.x), Float(point.y), &element)
        }
        guard let element else { return nil }
        let labels = [kAXTitleAttribute, kAXDescriptionAttribute, kAXHelpAttribute]
        let text = labels.compactMap { attribute(element, $0) as? String }.joined(separator: " ").lowercased()
        let important = ["delete", "erase", "empty trash", "remove", "submit", "send", "buy", "purchase", "checkout",
                         "authorize", "approve", "install", "allow", "confirm", "share", "pay now", "удалить",
                         "стереть", "отправить", "оплатить", "купить", "разрешить", "установить", "подтвердить"]
        return important.contains(where: { text.contains($0) }) ? text : nil
    }

    private func apply(_ request: ComputerRequest, _ interaction: Interaction, to snap: IndexedSnapshot,
                       foreground: Bool, check: () throws -> Void) throws -> [[String: Any]] {
        let element = interaction.element
        let point = interaction.point
        let clicked = interaction.clicked
        func willDispatch() throws {
            try check()
            try reserve(snap, for: request)
            snapshots = snapshots.filter { !$0.value.target.overlaps(snap.target) }
            targetUpdates[snap.pid, default: 0] &+= 1
            if let location = point, snap.bounds?.contains(location) == true {
                cursors.show(scope: request.scope, workspace: request.workspace, conversation: request.conversation,
                             app: snap.bundle, at: location, clicked: clicked)
            }
        }

        let effect: String
        let method: String
        if let element, !clicked {
            guard let value = request.arguments["text"] as? String, value.utf16.count <= 8_192 else {
                throw ComputerRefusal("invalid_request", "Text up to 8192 UTF-16 code units is required")
            }
            var settable: DarwinBoolean = false
            let status = AXUIElementIsAttributeSettable(element, kAXValueAttribute as CFString, &settable)
            if status == .success && settable.boolValue {
                try willDispatch()
                try verifyAction(AXUIElementSetAttributeValue(element, kAXValueAttribute as CFString, value as CFString))
                effect = (attribute(element, kAXValueAttribute) as? String == value) ? "confirmed" : "unverifiable"
                method = "ax"
            } else {
                guard status == .success || status == .attributeUnsupported else {
                    try verifyAction(status)
                    throw ComputerRefusal("ui_unavailable", "Text field is unavailable")
                }
                guard !value.isEmpty else {
                    throw ComputerRefusal("ui_unavailable", "Clearing text requires a settable Accessibility value")
                }
                try typeIntoFocusedElement(snap, element: element, text: value, dispatch: { try willDispatch() }, check: check)
                effect = "unverifiable"
                method = "background"
            }
        } else if let element, availableActions(element).contains(kAXPressAction) {
            let previous = observation(element)
            try willDispatch()
            try verifyAction(AXUIElementPerformAction(element, kAXPressAction as CFString))
            let current = observation(element)
            effect = previous != nil && current != nil && previous != current ? "confirmed" : "unverifiable"
            method = "ax"
        } else if let point {
            let events = try pointerEvents(snap, point: point, foreground: foreground)
            try willDispatch()
            let local = snap.bounds.map { CGPoint(x: point.x - $0.minX, y: point.y - $0.minY) }
            let experimental = post(events, pid: snap.pid, foreground: foreground, localPoint: local)
            effect = "unverifiable"
            method = foreground ? "foreground" : experimental ? "skylight" : "background"
        } else {
            throw ComputerRefusal("ui_unavailable", "No accessible click action or bounds")
        }
        return [text(["applied": true, "effect": effect, "delivery": method, "next": "Take a fresh snapshot and verify the effect"])]
    }

    private func verifyAction(_ status: AXError) throws {
        switch status {
        case .success: return
        case .invalidUIElement: throw ComputerRefusal("stale_document", "The AX element is stale")
        case .actionUnsupported, .attributeUnsupported, .notImplemented:
            throw ComputerRefusal("ui_unavailable", "The requested AX operation is unavailable")
        default: throw ComputerRefusal("outcome_unknown", "Accessibility did not confirm the action")
        }
    }

    private func pointerEvents(_ snap: IndexedSnapshot, point: CGPoint, foreground: Bool) throws -> [CGEvent] {
        guard let bounds = snap.bounds, bounds.contains(point), let id = snap.windowID,
              windowIsCurrent(id, pid: snap.pid, bounds: bounds) else {
            throw ComputerRefusal("stale_document", "Take a fresh vision or som snapshot of the target window")
        }
        let app = AXUIElementCreateApplication(snap.pid)
        if let window = snap.axWindow, let focused = activeWindow(app), !CFEqual(window, focused), !foreground {
            throw ComputerRefusal("ui_unavailable", "Background pointer input needs the target app's active window")
        }
        if foreground {
            guard NSWorkspace.shared.frontmostApplication?.processIdentifier == snap.pid,
                  frontWindow(at: point) == id else {
                throw ComputerRefusal("ui_unavailable", "The target point is covered by another window")
            }
        }
        let source = foreground ? AXUIElementCreateSystemWide() : app
        var hit: AXUIElement?
        if AXUIElementCopyElementAtPosition(source, Float(point.x), Float(point.y), &hit) == .success, let hit {
            var owner: pid_t = 0
            guard AXUIElementGetPid(hit, &owner) == .success, owner == snap.pid,
                  let role = attribute(hit, kAXRoleAttribute) as? String, !isSecure(hit, role: role) else {
                throw ComputerRefusal("needs_permission", "The selected point is protected or belongs to a different app")
            }
        } else if !foreground {
            throw ComputerRefusal("ui_unavailable", "Background hit testing failed. Ask for explicit foreground control if this app requires it.")
        }
        let kinds: [CGEventType] = foreground ? [.mouseMoved, .leftMouseDown, .leftMouseUp] : [.leftMouseDown, .leftMouseUp]
        return try kinds.map { kind in
            guard let event = CGEvent(mouseEventSource: nil, mouseType: kind, mouseCursorPosition: point, mouseButton: .left) else {
                throw ComputerRefusal("ui_unavailable", "The Mac could not create a pointer event")
            }
            event.setIntegerValueField(.mouseEventWindowUnderMousePointer, value: Int64(id))
            event.setIntegerValueField(.mouseEventWindowUnderMousePointerThatCanHandleThisEvent, value: Int64(id))
            if kind != .mouseMoved { event.setIntegerValueField(.mouseEventClickState, value: 1) }
            return event
        }
    }

    private func typeIntoFocusedElement(_ snap: IndexedSnapshot, element: AXUIElement, text: String,
                                        dispatch: () throws -> Void, check: () throws -> Void) throws {
        let app = AXUIElementCreateApplication(snap.pid)
        func focused() -> Bool {
            attribute(app, kAXFocusedUIElementAttribute).map { CFEqual($0, element) } == true
        }
        guard focused() else {
            throw ComputerRefusal("ui_unavailable", "Keyboard input requires focus in the target element")
        }

        var events: [CGEvent] = []
        for character in text {
            let utf16 = Array(String(character).utf16)
            guard let down = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: true),
                  let up = CGEvent(keyboardEventSource: nil, virtualKey: 0, keyDown: false) else {
                throw ComputerRefusal("ui_unavailable", "The Mac could not allocate a keyboard event")
            }
            utf16.withUnsafeBufferPointer {
                down.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
                up.keyboardSetUnicodeString(stringLength: $0.count, unicodeString: $0.baseAddress)
            }
            events.append(contentsOf: [down, up])
        }
        try check()
        guard focused() else {
            throw ComputerRefusal("stale_document", "Keyboard focus moved before typing")
        }
        try dispatch()
        _ = post(events, pid: snap.pid, foreground: false)
    }

    private func post(_ events: [CGEvent], pid: pid_t, foreground: Bool, localPoint: CGPoint? = nil) -> Bool {
        let useSkyLight = !foreground && localPoint != nil && skyLight != nil
        for event in events {
            event.setIntegerValueField(.eventSourceUserData, value: ScreenShield.syntheticEvent)
            if foreground {
                event.post(tap: .cghidEventTap)
            } else if let skyLight, let localPoint {
                skyLight.send(event, to: pid, at: localPoint)
            } else {
                event.postToPid(pid)
            }
        }
        return useSkyLight
    }
}

private func availableWindows(pid: pid_t) async throws -> [SCWindow] {
    let available = try await SCShareableContent.excludingDesktopWindows(true, onScreenWindowsOnly: false)
    return available.windows.filter { window in
        guard let owner = window.owningApplication,
              owner.processID == pid, window.isOnScreen, window.windowLayer == 0,
              !protected(app: owner.bundleIdentifier, name: owner.applicationName) else { return false }
        return window.frame.width > 1 && window.frame.height > 1
    }
}

private func matches(_ a: CGRect, _ b: CGRect) -> Bool {
    abs(a.minX - b.minX) < 2 && abs(a.minY - b.minY) < 2
        && abs(a.width - b.width) < 3 && abs(a.height - b.height) < 3
}

private func windowBounds(_ info: [String: Any]) -> CGRect? {
    guard let raw = info[kCGWindowBounds as String] as? [String: Any] else { return nil }
    return CGRect(dictionaryRepresentation: raw as CFDictionary)
}

private func windowIsCurrent(_ id: CGWindowID, pid: pid_t, bounds: CGRect) -> Bool {
    let rows = CGWindowListCopyWindowInfo(.optionIncludingWindow, id) as? [[String: Any]] ?? []
    return rows.contains { info in
        info[kCGWindowNumber as String] as? CGWindowID == id &&
            info[kCGWindowOwnerPID as String] as? pid_t == pid &&
            windowBounds(info).map { matches($0, bounds) } == true
    }
}

private func frontWindow(at point: CGPoint) -> CGWindowID? {
    let rows = CGWindowListCopyWindowInfo([.optionOnScreenOnly, .excludeDesktopElements], kCGNullWindowID) as? [[String: Any]] ?? []
    let window = rows.first { info in
        info[kCGWindowOwnerPID as String] as? pid_t != ProcessInfo.processInfo.processIdentifier &&
            (info[kCGWindowLayer as String] as? Int ?? -1) >= 0 &&
            (info[kCGWindowAlpha as String] as? Double ?? 1) > 0 &&
            windowBounds(info)?.contains(point) == true
    }
    return window?[kCGWindowNumber as String] as? CGWindowID
}

@MainActor
private func groundingJPEG(_ source: CGImage, maxPixels: Double, expand: Bool = false) throws -> String {
    let fit = sqrt(maxPixels / (Double(source.width) * Double(source.height)))
    let scale = expand ? fit : min(1, fit)
    var image = source
    if scale != 1 {
        guard let context = CGContext(data: nil, width: max(1, Int(Double(source.width) * scale)),
                                      height: max(1, Int(Double(source.height) * scale)), bitsPerComponent: 8,
                                      bytesPerRow: 0, space: CGColorSpaceCreateDeviceRGB(),
                                      bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) else {
            throw ComputerRefusal("ui_unavailable", "The model image could not be resized")
        }
        context.interpolationQuality = .high
        context.draw(source, in: CGRect(x: 0, y: 0, width: context.width, height: context.height))
        guard let resized = context.makeImage() else {
            throw ComputerRefusal("ui_unavailable", "The model image could not be resized")
        }
        image = resized
    }
    guard let data = NSBitmapImageRep(cgImage: image).representation(using: .jpeg, properties: [.compressionFactor: 0.85]),
          data.count <= 4 * 1024 * 1024 else {
        throw ComputerRefusal("ui_unavailable", "The model image exceeds the capture limit")
    }
    return data.base64EncodedString()
}

@MainActor
private func screenshotContent(_ source: CGImage, marks: [[String: Any]], window: CGSize) throws -> [String: Any] {
    var image = source
    if !marks.isEmpty, let context = CGContext(data: nil, width: source.width, height: source.height,
                                              bitsPerComponent: 8, bytesPerRow: 0,
                                              space: CGColorSpaceCreateDeviceRGB(),
                                              bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue) {
        let size = CGSize(width: source.width, height: source.height)
        context.draw(source, in: CGRect(origin: .zero, size: size))
        NSGraphicsContext.saveGraphicsState()
        NSGraphicsContext.current = NSGraphicsContext(cgContext: context, flipped: false)
        let style: [NSAttributedString.Key: Any] = [
            .font: NSFont.monospacedDigitSystemFont(ofSize: 11, weight: .semibold),
            .foregroundColor: NSColor.white,
        ]
        var labels: [CGRect] = []
        for mark in marks.reversed() {
            guard labels.count < 64, let id = mark["id"] as? Int,
                  let actions = mark["actions"] as? [String], !actions.isEmpty,
                  let box = mark["frame"] as? [String: CGFloat], let x = box["x"], let y = box["y"],
                  let w = box["width"], let h = box["height"] else { continue }
            let rect = CGRect(x: x * size.width / window.width,
                              y: size.height - (y + h) * size.height / window.height,
                              width: w * size.width / window.width, height: h * size.height / window.height)
                .intersection(CGRect(origin: .zero, size: size))
            guard rect.width >= 4, rect.height >= 4, !rect.isNull else { continue }
            let label = NSAttributedString(string: String(id), attributes: style)
            let fit = label.size()
            let pill = CGRect(x: min(rect.minX, size.width - fit.width - 6),
                              y: min(max(rect.minY, rect.maxY - fit.height - 2), size.height - fit.height - 2),
                              width: fit.width + 6, height: fit.height + 2)
            guard !labels.contains(where: { $0.intersects(pill) }) else { continue }
            labels.append(pill)
            NSColor.systemBlue.setStroke()
            NSBezierPath(rect: rect).stroke()
            NSColor(calibratedRed: 0.05, green: 0.27, blue: 0.68, alpha: 0.95).setFill()
            NSBezierPath(roundedRect: pill, xRadius: 3, yRadius: 3).fill()
            label.draw(at: CGPoint(x: pill.minX + 3, y: pill.minY + 1))
        }
        NSGraphicsContext.restoreGraphicsState()
        image = context.makeImage() ?? source
    }
    guard let bytes = NSBitmapImageRep(cgImage: image).representation(using: .jpeg, properties: [.compressionFactor: 0.75]),
          bytes.count <= 8 * 1024 * 1024 else { throw ComputerRefusal("ui_unavailable", "The captured image is too large") }
    return ["type": "image", "mimeType": "image/jpeg", "data": bytes.base64EncodedString()]
}

private let allowedComputerApplications = ProcessInfo.processInfo.environment["HARNESSLY_COMPUTER_ALLOWED_APPS"].map {
    Set($0.split(separator: ",").map { $0.trimmingCharacters(in: .whitespacesAndNewlines).lowercased() })
}

private func protected(app: String, name: String?) -> Bool {
    let id = app.lowercased()
    if let allowedComputerApplications, !allowedComputerApplications.contains(id) { return true }
    if id.hasPrefix("ru.harnessly.") || id.hasPrefix("io.harnessly.") || id.hasPrefix("com.apple.security")
        || id.hasPrefix("dev.warp.") { return true }
    let forbidden = [
        "com.apple.terminal", "com.googlecode.iterm2", "dev.warp.warp-stable", "com.mitchellh.ghostty",
        "com.apple.loginwindow", "com.apple.systempreferences", "com.apple.systemsettings",
        "com.apple.keychainaccess", "com.apple.passwords", "com.apple.screensaver.engine",
        "com.apple.authenticationservicesui",
        "com.github.wez.wezterm", "org.alacritty", "net.kovidgoyal.kitty", "com.raphaelamorim.rio",
    ]
    if forbidden.contains(id) { return true }
    let haystack = id + " " + (name?.lowercased() ?? "")
    return ["harnessly", "terminal emulator", "1password", "bitwarden", "keepass", "keepersecurity",
            "lastpass", "dashlane", "protonpass", "enpass"].contains {
        haystack.contains($0)
    }
}

private func elementBelongsTo(_ element: AXUIElement, snapshot: IndexedSnapshot) -> Bool {
    guard let window = snapshot.axWindow else { return false }
    if CFEqual(element, window) { return true }
    if let owner = attribute(element, kAXWindowAttribute), CFGetTypeID(owner) == AXUIElementGetTypeID() {
        return CFEqual(owner, window)
    }
    var current = element
    for _ in 0..<24 {
        guard let parent = attribute(current, kAXParentAttribute), CFGetTypeID(parent) == AXUIElementGetTypeID() else { return false }
        if CFEqual(parent, window) { return true }
        if CFEqual(parent, current) { return false }
        current = parent as! AXUIElement
    }
    return false
}

private func scalar(_ value: Any?) -> CGFloat? {
    guard let number = value as? NSNumber, CFGetTypeID(number) != CFBooleanGetTypeID(), number.doubleValue.isFinite else { return nil }
    return CGFloat(number.doubleValue)
}

private func integer<T: FixedWidthInteger>(_ value: Any?) -> T? {
    guard let number = value as? NSNumber, CFGetTypeID(number) != CFBooleanGetTypeID() else { return nil }
    return T(exactly: number.doubleValue)
}

private func text(_ payload: Any) -> [String: Any] {
    let data = try! JSONSerialization.data(withJSONObject: payload, options: [.sortedKeys])
    return ["type": "text", "text": String(decoding: data, as: UTF8.self)]
}

@_cdecl("hl_app_computer")
func appComputer(_ input: UnsafePointer<CChar>, _ deadlineMs: UInt64, _ generation: UInt64) -> UnsafeMutablePointer<CChar>? {
    let nowMs = UInt64(Date().timeIntervalSince1970 * 1_000)
    guard deadlineMs > nowMs, deadlineMs - nowMs <= 60_000 else { return nil }
    let deadline = DispatchTime.now() + .milliseconds(Int(deadlineMs - nowMs))
    let data = Data(String(cString: input).utf8)
    let box = ReplyBox()
    Task { @MainActor in
        guard let request = ComputerRequest(data: data, deadline: deadline, generation: generation) else {
            box.finish(refused("invalid_request", "Malformed computer call"))
            return
        }
        let reply = await ComputerUse.shared.run(request)
        box.finish(reply)
    }
    guard let data = box.wait(until: deadline), let reply = String(data: data, encoding: .utf8) else { return nil }
    return strdup(reply)
}
