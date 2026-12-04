import AppKit
import SwiftUI
import XCTest
@testable import AgentNotch

final class NotchSnapshotTests: XCTestCase {
    @MainActor
    func testNotchScenes() throws {
        NSApplication.shared.setActivationPolicy(.accessory)
        XCTAssertTrue(NotchStyle.interRegistered)
        let now = Date(timeIntervalSince1970: 1_767_225_600)
        let metrics = NotchMetrics(notchWidth: 185, topHeight: 32)
        let team = "2016A191-F973-472A-BC40-86595C8DF27A"
        let bank = "8716A191-F973-472A-BC40-86595C8DF27A"
        let personal = "9016A191-F973-472A-BC40-86595C8DF27A"
        let shell = agent(team, "shell", "Шелл на Tauri 3", "Запускает тесты", "claude", "Opus 5.5", 14, now)
        let report = agent(personal, "report", "Отчёт по продажам", "Вводит итог в Numbers", "claude", "Opus 5.5", 3, now)
        let review = agent(bank, "review", "Ревью договора", "Ждёт ответа", "claude", "Opus 5.5", 6, now, question: true)
        let notch = agent(team, "notch", "Умная чёлка", "Проверяет SwiftUI", "codex", "Codex", 32, now)
        let migration = agent(team, "migration", "Миграция платежей", "Ждёт CI", "codex", "Codex", 48, now)
        let digest = agent(personal, "digest", "Дайджест утра", "Собирает задачи", "claude", "Sonnet 5.5", 1, now)
        let finished = NotchCompletion(id: report.id, name: report.name, date: now.addingTimeInterval(-120), target: report.target)
        let meeting = NotchMeeting(title: "Созвон команды", start: now.addingTimeInterval(480),
                                   end: now.addingTimeInterval(2280), url: URL(string: "https://example.com/meet"))
        let snapshot = NotchSnapshot(
            spaces: [.init(id: team, name: "Команда"), .init(id: bank, name: "Банк"), .init(id: personal, name: "Личное")],
            agents: [review, shell, notch, report, migration, digest],
            computerUse: [.init(id: report.id, label: report.name, application: "Numbers",
                                color: NSColor(srgbRed: 212 / 255, green: 1, blue: 58 / 255, alpha: 1))],
            unreadCompletions: [finished], meeting: meeting
        )
        let output = ProcessInfo.processInfo.environment["AGENT_NOTCH_SNAPSHOTS"].map {
            URL(fileURLWithPath: $0, isDirectory: true)
        }
        if let output { try FileManager.default.createDirectory(at: output, withIntermediateDirectories: true) }

        let scenes: [(String, NotchSnapshot, NotchSurface?, NotchWidget?, NotchWidget?, NotchPeek?)] = [
            ("01-idle", .init(), nil, nil, nil, nil),
            ("02-compact", snapshot, nil, .agents, .meeting, nil),
            ("03-agents", snapshot, .widget(.agents), .agents, .meeting, nil),
            ("04-chat", snapshot, .chat(shell.id), .agents, .meeting, nil),
            ("05-left-question", snapshot, .widget(.question), .question, .meeting, nil),
            ("06-left-computer", snapshot, .widget(.computer), .computer, .completed, nil),
            ("07-right-meeting", snapshot, .widget(.meeting), .agents, .meeting, nil),
            ("08-right-completed", snapshot, .widget(.completed), .agents, .completed, nil),
            ("09-peek", snapshot, nil, .computer, .completed,
             .init(kind: .completion, title: "Отчёт по продажам готов", subtitle: "2 мин")),
        ]

        for (name, state, surface, left, right, peek) in scenes {
            let renderer = ImageRenderer(content: NotchView(
                snapshot: state, metrics: metrics, surface: surface, left: left, right: right, peek: peek, referenceDate: now
            ))
            renderer.scale = 2
            let image = try XCTUnwrap(renderer.cgImage, name)
            let bitmap = NSBitmapImageRep(cgImage: image)
            let png = try XCTUnwrap(bitmap.representation(using: .png, properties: [:]), name)
            if let output { try png.write(to: output.appendingPathComponent(name + ".png")) }

            XCTAssertEqual(image.width, 1120, name)
            XCTAssertEqual(image.height, 920, name)
            let height = surface.map(metrics.height(for:)) ?? (peek == nil ? metrics.topHeight : metrics.peekHeight)
            XCTAssertGreaterThan(bitmap.colorAt(x: 560, y: Int(height * 2 - 5))?.alphaComponent ?? 0, 0.95, name)
            XCTAssertLessThan(bitmap.colorAt(x: 560, y: Int(height * 2 + 5))?.alphaComponent ?? 1, 0.05, name)
            if surface != nil {
                XCTAssertTrue(hasText(bitmap), "The content of \(name) is visible on the snapshot")
            }
        }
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
            steps: ["Собрал CEF-хелперы", "Подписал ad hoc", "Загрузил на раннер", status].enumerated().map {
                NotchStep(label: $0.element, at: now.addingTimeInterval(Double($0.offset - 3) * 90))
            },
            about: id == "shell" ? "Собирает .dmg на macOS-раннере и прогоняет смоук." : nil
        )
    }

    private func hasText(_ bitmap: NSBitmapImageRep) -> Bool {
        (86..<225).contains { y in
            (170..<910).contains { x in
                guard let pixel = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { return false }
                return pixel.alphaComponent > 0.9 && pixel.redComponent > 0.65
                    && pixel.greenComponent > 0.65 && pixel.blueComponent > 0.65
            }
        }
    }
}
