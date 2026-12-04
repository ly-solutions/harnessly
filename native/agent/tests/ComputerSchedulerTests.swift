import Foundation

@main
struct ComputerSchedulerTests {
    @MainActor
    static func main() async throws {
        let scheduler = ComputerScheduler()
        let first = ComputerWindow(pid: 100, window: 12)
        let second = ComputerWindow(pid: 100, window: 13)
        let otherApp = ComputerWindow(pid: 200, window: 12)
        let app = ComputerWindow(pid: 100, window: nil)
        let start = DispatchTime.now()

        precondition(scheduler.reserve(first, for: "first", now: start))
        precondition(!scheduler.reserve(first, for: "second", now: start))
        precondition(scheduler.reserve(second, for: "second", now: start))
        precondition(scheduler.reserve(otherApp, for: "third", now: start))
        precondition(!scheduler.reserve(app, for: "first", now: start))
        precondition(scheduler.release(pid: 100) == Set(["first", "second"]))
        precondition(!scheduler.reserve(otherApp, for: "first", now: start))
        precondition(scheduler.reserve(first, for: "first", now: start))
        precondition(scheduler.reserve(first, for: "first", now: start + .seconds(15)))
        precondition(!scheduler.reserve(first, for: "second", now: start + .seconds(20)))
        precondition(scheduler.reserve(first, for: "second", now: start + .seconds(35)))
        scheduler.release(for: "second")
        precondition(scheduler.reserve(first, for: "first", now: start + .seconds(36)))
        scheduler.reset()
        precondition(scheduler.reserve(first, for: "second", now: start + .seconds(37)))
        print("PASS window lease isolation, renewal, expiry, and release")

        var foreground = 0
        let a = Task {
            try await scheduler.withForeground(check: {}) { check in
                precondition(foreground == 0)
                foreground += 1
                defer { foreground -= 1 }
                try await Task.sleep(nanoseconds: 80_000_000)
                try check()
            }
        }
        let b = Task {
            try await scheduler.withForeground(check: {}) { _ in
                precondition(foreground == 0)
            }
        }
        try await a.value
        try await b.value
        try await scheduler.withForeground(check: {}) { check in
            scheduler.interruptForeground()
            do {
                try check()
                preconditionFailure("An interrupted foreground action must abort")
            } catch let refusal as ComputerRefusal {
                precondition(refusal.code == "ui_unavailable")
            }
        }
        try await scheduler.withForeground(check: {}) { check in try check() }
        print("PASS exclusive foreground input, interruption, recovery")
    }
}
