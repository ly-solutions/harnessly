import AppKit
import Darwin
import XCTest
@testable import AgentNotch

final class NotchCPUBenchmark: XCTestCase {
    private struct Sample {
        let cpu: Double
        let wall: Double

        static func now() throws -> Sample {
            var usage = rusage()
            guard getrusage(RUSAGE_SELF, &usage) == 0 else {
                throw POSIXError(.EIO)
            }
            func seconds(_ time: timeval) -> Double {
                Double(time.tv_sec) + Double(time.tv_usec) / 1_000_000
            }
            return Sample(cpu: seconds(usage.ru_utime) + seconds(usage.ru_stime),
                          wall: ProcessInfo.processInfo.systemUptime)
        }

        func percent(since previous: Sample) -> Double {
            (cpu - previous.cpu) / (wall - previous.wall) * 100
        }
    }

    @MainActor
    func testNotchCPU() async throws {
        guard let output = ProcessInfo.processInfo.environment["AGENT_NOTCH_CPU_REPORT"] else {
            throw XCTSkip("Set AGENT_NOTCH_CPU_REPORT to run the notch CPU benchmark")
        }
        NSApplication.shared.setActivationPolicy(.accessory)
        let domain = "ru.harnessly.notch.cpu.\(UUID().uuidString)"
        let defaults = try XCTUnwrap(UserDefaults(suiteName: domain))
        let notch = AgentNotch(defaults: defaults, stopComputerUse: {}, updateAction: { _, _ in },
                               answer: { _, _, _, reply in reply(false) },
                               desktopDecision: { _, _, reply in reply(false) },
                               attach: { _, _, reply in reply(false) })
        defer {
            notch.setEnabled(false)
            defaults.removePersistentDomain(forName: domain)
        }
        XCTAssertTrue(notch.hasDisplayPanel)
        try await Task.sleep(for: .seconds(2))
        let idleStart = try Sample.now()
        try await Task.sleep(for: .seconds(12))
        let idleEnd = try Sample.now()
        let idle = idleEnd.percent(since: idleStart)

        let id = NotchChatID(workspace: "test", conversation: "tab-cpu")
        let state = NotchSnapshot(spaces: [.init(id: "test", name: "Команда")], agents: [
            .init(id: id, name: "Проверка чёлки", status: "Работает", startedAt: .now, progress: nil)
        ])
        notch.update(state, announce: false)
        try await Task.sleep(for: .seconds(1))
        let animationStart = try Sample.now()
        let transitions = 16
        var observed = 0
        for index in 0..<transitions {
            notch.toggleFromKeyboard()
            if notch.hasPresentedDetail == (index.isMultiple(of: 2)) { observed += 1 }
            try await Task.sleep(for: .milliseconds(500))
        }
        let animationEnd = try Sample.now()
        let animated = animationEnd.percent(since: animationStart)
        let report: [String: Any] = [
            "scope": "SwiftUI notch panel and its XCTest host, percent of one CPU core",
            "idlePercent": idle,
            "animatedPercent": animated,
            "idleSeconds": idleEnd.wall - idleStart.wall,
            "animatedSeconds": animationEnd.wall - animationStart.wall,
            "transitions": observed,
            "displayMaximumHz": NSScreen.main?.maximumFramesPerSecond ?? 0,
            "verified120Hz": false,
        ]
        let data = try JSONSerialization.data(withJSONObject: report, options: [.prettyPrinted, .sortedKeys])
        try data.write(to: URL(fileURLWithPath: output))
        print(String(decoding: data, as: UTF8.self))
        XCTAssertEqual(observed, transitions)
        XCTAssertLessThan(idle, 0.5)
    }
}
