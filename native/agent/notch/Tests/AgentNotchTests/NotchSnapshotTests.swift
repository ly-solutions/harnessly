import AppKit
import SwiftUI
import XCTest
@testable import AgentNotch

final class NotchSnapshotTests: XCTestCase {
    @MainActor
    func testSevenScenes() throws {
        NSApplication.shared.setActivationPolicy(.accessory)
        XCTAssertTrue(NotchStyle.interRegistered)
        let referenceDate = Date(timeIntervalSince1970: 1_767_225_600)
        let metrics = NotchMetrics(notchWidth: 184, topHeight: 32)
        let primary = NotchAgent(
            id: .init(workspace: "team", conversation: "shell"),
            name: "Шелл на Tauri 3", status: "Собирает .dmg на macOS-раннере",
            startedAt: referenceDate.addingTimeInterval(-134), progress: 0.54
        )
        let sales = NotchAgent(
            id: .init(workspace: "personal", conversation: "report"),
            name: "Отчёт по продажам", status: "Numbers — вводит итог в B14",
            startedAt: referenceDate.addingTimeInterval(-48), progress: 0.58
        )
        let bank = "8716A191-F973-472A-BC40-86595C8DF27A"
        let review = NotchAgent(
            id: .init(workspace: bank, conversation: "contract"),
            name: "Ревью договора", status: "Хочет открыть папку ~/Contracts",
            startedAt: referenceDate.addingTimeInterval(-362), progress: nil, needsReply: true,
            target: .init(id: .init(workspace: bank, conversation: "contract"), machine: "mac")
        )
        let active = NotchSnapshot(agents: [primary])
        let multiple = NotchSnapshot(agents: [primary, sales, primaryForAnotherWorkspace(primary)])
        let reply = NotchSnapshot(agents: [review])
        let computer = NotchSnapshot(agents: [sales], computerUse: [
            .init(id: sales.id, label: sales.name, application: "Numbers",
                  color: NSColor(srgbRed: 212 / 255, green: 1, blue: 58 / 255, alpha: 1)),
        ])
        let done = NotchPeek(kind: .completion, title: "Отчёт по продажам готов", subtitle: "3 мин")
        let ask = NotchPeek(kind: .reply, title: "Ревью договора ждёт ответа", subtitle: "Банк")
        let open = NotchSnapshot(
            spaces: [.init(id: "team", name: "Команда"), .init(id: bank, name: "Банк"), .init(id: "personal", name: "Личное")],
            agents: [primary, sales, review]
        )
        let output = ProcessInfo.processInfo.environment["AGENT_NOTCH_SNAPSHOTS"].map {
            URL(fileURLWithPath: $0, isDirectory: true)
        }
        if let output { try FileManager.default.createDirectory(at: output, withIntermediateDirectories: true) }

        let cases: [(String, NotchScene, NotchSnapshot, Bool, NotchPeek?)] = [
            ("01-idle", .idle, .init(), false, nil),
            ("02-working", .working, active, false, nil),
            ("03-agents", .agents, multiple, false, nil),
            ("04-reply", .reply, reply, false, nil),
            ("05-computer", .computer, computer, false, nil),
            ("06-complete", .computer, computer, false, done),
            ("07-peek-reply", .reply, reply, false, ask),
            ("08-expanded", .reply, open, true, nil),
        ]
        for (name, scene, snapshot, expanded, peek) in cases {
            XCTAssertEqual(snapshot.scene, scene, name)
            let renderer = ImageRenderer(content: NotchView(
                snapshot: snapshot, metrics: metrics, expanded: expanded, peek: peek, referenceDate: referenceDate,
                approveOnce: expanded ? { _ in } : nil
            ))
            renderer.scale = 2
            let image = try XCTUnwrap(renderer.cgImage, name)
            let bitmap = NSBitmapImageRep(cgImage: image)
            let png = try XCTUnwrap(bitmap.representation(using: .png, properties: [:]), name)
            XCTAssertEqual(image.width, 920, name)
            XCTAssertEqual(image.height, 800, name)
            XCTAssertGreaterThan(png.count, 1000, name)

            let height = expanded ? metrics.cardHeight : (peek == nil ? metrics.topHeight : metrics.peekHeight)
            let width = expanded ? metrics.cardWidth : (peek == nil ? metrics.compactWidth(for: scene) : metrics.peekWidth)
            XCTAssertGreaterThan(bitmap.colorAt(x: 460, y: Int(height * 2 - 5))?.alphaComponent ?? 0, 0.95, name)
            XCTAssertLessThan(bitmap.colorAt(x: 460, y: Int(height * 2 + 5))?.alphaComponent ?? 1, 0.05, name)
            XCTAssertGreaterThan(bitmap.colorAt(x: Int(460 + width - 18), y: 30)?.alphaComponent ?? 0, 0.95, name)
            XCTAssertLessThan(bitmap.colorAt(x: Int(460 + width + 10), y: 30)?.alphaComponent ?? 1, 0.05, name)
            if expanded {
                XCTAssertTrue(hasVisibleTitle(bitmap), "The expanded snapshot must include an agent title")
            }
            if let output { try png.write(to: output.appendingPathComponent(name + ".png")) }
        }
    }

    private func hasVisibleTitle(_ bitmap: NSBitmapImageRep) -> Bool {
        (143..<175).contains { y in
            (170..<470).contains { x in
                guard let pixel = bitmap.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { return false }
                return pixel.alphaComponent > 0.9 && pixel.redComponent > 0.8
                    && pixel.greenComponent > 0.8 && pixel.blueComponent > 0.8
            }
        }
    }

    private func primaryForAnotherWorkspace(_ primary: NotchAgent) -> NotchAgent {
        .init(id: .init(workspace: "bank", conversation: "checks"), name: "Проверка", status: primary.status,
              startedAt: primary.startedAt, progress: nil)
    }
}
