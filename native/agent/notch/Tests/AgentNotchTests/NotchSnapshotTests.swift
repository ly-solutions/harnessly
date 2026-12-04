import AppKit
import SwiftUI
import XCTest
@testable import AgentNotch

final class NotchSnapshotTests: XCTestCase {
    func testClockUsesRussianTwentyFourHourFormat() throws {
        let utc = try XCTUnwrap(TimeZone(secondsFromGMT: 0))
        XCTAssertEqual(NotchStyle.clock(Date(timeIntervalSince1970: 4380), timeZone: utc), "01:13")
        XCTAssertEqual(NotchStyle.clock(Date(timeIntervalSince1970: 47400), timeZone: utc), "13:10")
    }

    @MainActor
    func testNotchScenes() throws {
        NSApplication.shared.setActivationPolicy(.accessory)
        XCTAssertTrue(NotchStyle.interRegistered)
        let now = Date(timeIntervalSince1970: 1_767_225_600)
        let metrics = NotchMetrics(notchWidth: 185, topHeight: 32)
        let team = "2016A191-F973-472A-BC40-86595C8DF27A"
        let bank = "8716A191-F973-472A-BC40-86595C8DF27A"
        let personal = "9016A191-F973-472A-BC40-86595C8DF27A"
        let shell = agent(team, "shell", "Шелл на Tauri 3", "Работает", "claude", "Opus 5.5", 14, now)
        let report = agent(personal, "report", "Отчёт по продажам", "Работает", "claude", "Opus 5.5", 3, now)
        let review = agent(bank, "review", "Ревью договора", "Ждёт ответа", "claude", "Opus 5.5", 6, now, question: true)
        let notch = agent(team, "notch", "Умная чёлка", "Работает", "codex", "Codex", 32, now)
        let migration = agent(team, "migration", "Миграция платежей", "Работает", "codex", "Codex", 48, now)
        let digest = agent(personal, "digest", "Дайджест утра", "Работает", "claude", "Sonnet 5.5", 1, now)
        let finished = NotchCompletion(
            id: report.id, name: report.name, date: now.addingTimeInterval(-120), target: report.target,
            answer: "Итог Q4 — 26,0 млн, +14% к Q3. Москва дала 58% роста.",
            artifacts: [.init(kind: "delivery", title: "Продажи Q4", url: nil),
                        .init(kind: "doc", title: "Сводка", url: URL(string: "https://example.com/doc"))], provider: report.provider
        )
        let item = NotchInboxItem(id: "mention:1", kind: "comment", title: "Комментарий к сводке",
                                  text: "А откат проверили на копии?", url: URL(string: "https://example.com/doc"),
                                  at: 1_767_225_590_000)
        let availableApps = ["com.apple.iWork.Numbers", "com.apple.Safari", "com.apple.finder"]
            .map { NotchApplicationInfo.resolve($0) }
        let app = try XCTUnwrap(availableApps.first { $0.icon != nil })
        let snapshot = NotchSnapshot(
            spaces: [.init(id: team, name: "Команда"), .init(id: bank, name: "Банк"), .init(id: personal, name: "Личное")],
            agents: [review, shell, notch, report, migration, digest],
            computerUse: [.init(id: report.id, label: report.name, application: app.name,
                                color: NSColor(srgbRed: 212 / 255, green: 1, blue: 58 / 255, alpha: 1),
                                icon: app.icon, activity: .type)],
            completion: finished, unreadCompletions: [finished],
            limits: [.init(machineId: "mac", provider: "claude", model: "Opus", window: "seven_day",
                           usedPct: 92, resetsAt: 1_767_230_000_000),
                     .init(machineId: "mac", provider: "claude", model: "Sonnet", window: "seven_day",
                           usedPct: 41, resetsAt: 1_767_230_000_000),
                     .init(machineId: "mac", provider: "codex", model: nil, window: "five_hour",
                           usedPct: 63, resetsAt: 1_767_230_000_000)],
            inbox: [item]
        )
        var update = NotchSnapshot()
        update.update = .init(version: "0.3.15", note: "Чёлка и быстрый вход")
        var oneAgent = NotchSnapshot()
        oneAgent.agents = [shell]
        let permission = NotchSnapshot(
            spaces: [.init(id: team, name: "Команда")],
            desktopRequests: [.init(
                id: .init(workspace: team, request: "10000000-0000-4000-8000-000000000001"),
                expiresAt: now.addingTimeInterval(60),
                kind: .permission(kind: .files, device: "dv_test", target: "~/Documents/Отчёты",
                                  reason: "Агенту нужно прочитать файл")
            )]
        )
        var answering = snapshot
        answering.answers[try XCTUnwrap(review.question?.id)] = .sending
        var optIn = NotchSnapshot(spaces: [.init(id: team, name: "Команда")])
        optIn.desktopRequests = [
            .init(id: .init(workspace: team, request: "aaaaaaaaaaaaaaaaaaaa"), expiresAt: now.addingTimeInterval(60))
        ]
        let drop = NotchSnapshot(
            spaces: [.init(id: team, name: "Команда"), .init(id: bank, name: "Банк")],
            dropTargets: [
                .init(target: try XCTUnwrap(shell.target), name: shell.name, provider: shell.provider,
                      updatedAt: 0, deviceID: "dv_test"),
                .init(target: try XCTUnwrap(review.target), name: review.name, provider: review.provider,
                      updatedAt: 0, deviceID: "dv_bank")
            ],
            fileDrop: .ready(.init(id: try XCTUnwrap(UUID(uuidString: team)), name: "Скрин дашборда.png"))
        )
        let output = ProcessInfo.processInfo.environment["AGENT_NOTCH_SNAPSHOTS"].map {
            URL(fileURLWithPath: $0, isDirectory: true)
        }
        if let output { try FileManager.default.createDirectory(at: output, withIntermediateDirectories: true) }

        let scenes: [(String, NotchSnapshot, NotchSurface?, NotchWidget?, NotchWidget?, NotchPeek?)] = [
            ("01-idle", .init(), nil, nil, nil, nil),
            ("02-compact", snapshot, nil, .agents, .agents, nil),
            ("03-agents", snapshot, .widget(.agents), .agents, .agents, nil),
            ("04-chat", snapshot, .chat(review.id), .question, .question, nil),
            ("05-computer", snapshot, .widget(.computer), .computer, .computer, nil),
            ("06-inbox", snapshot, .widget(.inbox), .inbox, .inbox, nil),
            ("07-final", snapshot, nil, .agents, .agents, .init(kind: .completion, title: report.name, subtitle: "")),
            ("08-limits", snapshot, .widget(.limits), .agents, .limits, nil),
            ("09-update", update, nil, nil, nil, nil),
            ("10-one-agent", oneAgent, .widget(.agents), .agents, .agents, nil),
            ("12-enable-mac", optIn, nil, .question, .question, nil),
            ("13-question-sending", answering, .chat(review.id), .question, .question, nil),
            ("14-device-permission", permission, nil, .question, .question, nil),
            ("15-file-drop", drop, .fileDrop, nil, nil, nil),
        ]

        var heights: [String: Int] = [:]
        for (name, state, surface, left, right, peek) in scenes {
            let view = NotchView(
                snapshot: state, metrics: metrics, surface: surface, left: left, right: right, peek: peek, referenceDate: now
            )
            let bitmap: NSBitmapImageRep
            if name == "04-chat" {
                let window = NotchPanel()
                window.host(view)
                window.setContentSize(metrics.canvas)
                window.center()
                window.orderFrontRegardless()
                bitmap = try capture(window)
                window.orderOut(nil)
            } else {
                let renderer = ImageRenderer(content: view)
                renderer.scale = 2
                let image = try XCTUnwrap(renderer.cgImage, name)
                XCTAssertEqual(image.width, 1120, name)
                XCTAssertEqual(image.height, 940, name)
                bitmap = NSBitmapImageRep(cgImage: image)
            }
            let png = try XCTUnwrap(bitmap.representation(using: .png, properties: [:]), name)
            if let output { try png.write(to: output.appendingPathComponent(name + ".png")) }

            let scale = Double(bitmap.pixelsHigh) / Double(metrics.canvas.height)
            if name != "04-chat" {
                let firstClear = (Int(31 * scale)..<bitmap.pixelsHigh).first { y in
                    (bitmap.colorAt(x: bitmap.pixelsWide / 2, y: y)?.alphaComponent ?? 0) < 0.05
                }
                heights[name] = Int(Double(try XCTUnwrap(firstClear, name)) * 2 / scale)
            }
            if surface != nil || peek != nil || state.update != nil || !state.desktopRequests.isEmpty {
                XCTAssertTrue(hasText(bitmap), "The content of \(name) is visible on the snapshot")
            }
        }
        let one = try XCTUnwrap(heights["10-one-agent"])
        let many = try XCTUnwrap(heights["03-agents"])
        XCTAssertLessThan(one, 300)
        XCTAssertLessThan(one, many - 100)
        XCTAssertLessThan(many, 780)
    }

    @MainActor
    func testReplyWindowRendersAndAcceptsCommandV() async throws {
        guard let output = ProcessInfo.processInfo.environment["AGENT_NOTCH_SNAPSHOTS"] else {
            throw XCTSkip("Window screenshots and keyboard input require a macOS GUI runner")
        }
        let destination = URL(fileURLWithPath: output, isDirectory: true)
        try FileManager.default.createDirectory(at: destination, withIntermediateDirectories: true)
        NSApplication.shared.setActivationPolicy(.accessory)
        let domain = "ru.harnessly.notch.reply-test.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: domain))
        var sent: [NotchItemAnswer] = []
        let notch = AgentNotch(
            defaults: defaults, stopComputerUse: {}, updateAction: { _, _ in },
            answer: { _, answers, _, reply in sent = answers; reply(true) },
            desktopDecision: { _, _, reply in reply(false) },
            attach: { _, _, reply in reply(false) }
        )
        defer {
            notch.setEnabled(false)
            defaults.removePersistentDomain(forName: domain)
        }
        let workspace = "8716A191-F973-472A-BC40-86595C8DF27A"
        let now = Date(timeIntervalSince1970: 1_767_225_600)
        let working = agent(workspace, "tab-review", "Ревью договора", "Работает", "claude", "Opus 5.5", 6, now)
        let review = agent(workspace, "tab-review", "Ревью договора", "Ждёт ответа", "claude", "Opus 5.5", 6, now,
                           question: true)
        let spaces = [NotchSpace(id: workspace, name: "Банк", feedReady: true)]
        notch.update(NotchSnapshot(spaces: spaces, agents: [working]), announce: false)
        notch.update(NotchSnapshot(spaces: spaces, agents: [review]))
        let window = try XCTUnwrap(notch.replyWindowForTesting)
        try await Task.sleep(for: .milliseconds(700))
        let content = try XCTUnwrap(window.contentView)
        let field = try XCTUnwrap(editableField(in: content), "The peek must host a real text field")
        try write(capture(window), to: destination.appendingPathComponent("11-question-peek.png"))

        let point = field.convert(NSPoint(x: field.bounds.midX, y: field.bounds.midY), to: nil)
        func click(_ type: NSEvent.EventType) throws -> NSEvent {
            try XCTUnwrap(NSEvent.mouseEvent(
                with: type, location: point, modifierFlags: [], timestamp: ProcessInfo.processInfo.systemUptime,
                windowNumber: window.windowNumber, context: nil, eventNumber: 1, clickCount: 1, pressure: 1
            ))
        }
        // NSTextField can enter a tracking loop while handling the press.
        // Make its release available before dispatching the press.
        NSApplication.shared.postEvent(try click(.leftMouseUp), atStart: true)
        NSApplication.shared.sendEvent(try click(.leftMouseDown))
        let editor = try XCTUnwrap(window.firstResponder as? NSTextView, "Clicking the field must give it focus")
        XCTAssertTrue(editor.isFieldEditor)

        let pasteboard = NSPasteboard.general
        let previous = (pasteboard.pasteboardItems ?? []).map { existing in
            let copy = NSPasteboardItem()
            for type in existing.types {
                if let data = existing.data(forType: type) { copy.setData(data, forType: type) }
            }
            return copy
        }
        pasteboard.clearContents()
        let text = "Ответ из чёлки"
        XCTAssertTrue(pasteboard.setString(text, forType: .string))
        let change = pasteboard.changeCount
        defer {
            if pasteboard.changeCount == change {
                pasteboard.clearContents()
                if !previous.isEmpty { pasteboard.writeObjects(previous) }
            }
        }
        try press("v", flags: .command, code: 9, in: window)
        XCTAssertEqual(editor.string, text)
        try await Task.sleep(for: .milliseconds(350))
        try write(capture(window), to: destination.appendingPathComponent("16-question-pasted.png"))
        try press("\r", flags: [], code: 36, in: window)
        try await Task.sleep(for: .milliseconds(150))
        XCTAssertEqual(sent, [.init(i: 0, choices: [], text: text)])
    }

    @MainActor
    private func editableField(in view: NSView) -> NSTextField? {
        if let field = view as? NSTextField, field.isEditable, !field.isHiddenOrHasHiddenAncestor,
           field.bounds.width > 10, field.bounds.height > 0
        {
            return field
        }
        return view.subviews.lazy.compactMap { self.editableField(in: $0) }.first
    }

    @MainActor
    private func capture(_ window: NSWindow) throws -> NSBitmapImageRep {
        let view = try XCTUnwrap(window.contentView)
        view.layoutSubtreeIfNeeded()
        window.displayIfNeeded()
        let bitmap = try XCTUnwrap(view.bitmapImageRepForCachingDisplay(in: view.bounds))
        view.cacheDisplay(in: view.bounds, to: bitmap)
        return bitmap
    }

    private func write(_ bitmap: NSBitmapImageRep, to url: URL) throws {
        try XCTUnwrap(bitmap.representation(using: .png, properties: [:])).write(to: url)
    }

    @MainActor
    private func press(_ character: String, flags: NSEvent.ModifierFlags, code: UInt16, in window: NSWindow) throws {
        let event = try XCTUnwrap(NSEvent.keyEvent(
            with: .keyDown, location: .zero, modifierFlags: flags, timestamp: ProcessInfo.processInfo.systemUptime,
            windowNumber: window.windowNumber, context: nil, characters: character,
            charactersIgnoringModifiers: character, isARepeat: false, keyCode: code
        ))
        NSApplication.shared.sendEvent(event)
    }

    private func agent(
        _ workspace: String, _ id: String, _ title: String, _ status: String, _ provider: String,
        _ model: String, _ minutes: Double, _ now: Date, question: Bool = false
    ) -> NotchAgent {
        let key = NotchChatID(workspace: workspace, conversation: id)
        return NotchAgent(
            id: key, name: title, status: status, startedAt: now.addingTimeInterval(-minutes * 60), progress: nil,
            needsReply: question, target: DesktopChatTarget(id: key, machine: "mac"),
            provider: provider, model: model,
            questionID: question ? "q:review" : nil,
            gate: question ? .init(id: "q:review", items: [.init(
                text: "можно прочитать папку договоров?", multi: false,
                options: [.init(id: "0", label: "Разрешить", scope: nil), .init(id: "1", label: "Нет", scope: nil)]
            )]) : nil,
            about: id == "shell" ? "Собирает .dmg на macOS-раннере и прогоняет смоук." : nil,
            deviceID: "dv_test", updatedAt: now
        )
    }

    private func hasText(_ bitmap: NSBitmapImageRep) -> Bool {
        (86..<min(225, bitmap.pixelsHigh)).contains { y in
            (170..<min(910, bitmap.pixelsWide)).contains { x in
                guard let pixel = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { return false }
                return pixel.alphaComponent > 0.9 && pixel.redComponent > 0.65
                    && pixel.greenComponent > 0.65 && pixel.blueComponent > 0.65
            }
        }
    }
}
