import Foundation

struct ComputerRefusal: Error {
    let code: String
    let reason: String

    init(_ code: String, _ reason: String) {
        self.code = code
        self.reason = reason
    }
}

struct ComputerWindow: Hashable {
    let pid: Int32
    let window: UInt32?

    func overlaps(_ other: ComputerWindow) -> Bool {
        pid == other.pid && (window == nil || other.window == nil || window == other.window)
    }
}

@MainActor
final class ComputerScheduler {
    private struct Lease {
        let scope: String
        let expiry: DispatchTime
    }

    static let leaseSeconds = 20
    private var leases: [ComputerWindow: Lease] = [:]
    private var queue: [UUID] = []
    private var seat: UUID?
    private var interruption: UInt64 = 0

    func reserve(_ target: ComputerWindow, for scope: String, now: DispatchTime = .now()) -> Bool {
        leases = leases.filter { $0.value.expiry > now }
        guard !leases.contains(where: { $0.value.scope != scope && $0.key.overlaps(target) }) else { return false }
        leases[target] = Lease(scope: scope, expiry: now + .seconds(Self.leaseSeconds))
        return true
    }

    func release(for scope: String) {
        leases = leases.filter { $0.value.scope != scope }
    }

    func release(pid: Int32) -> Set<String> {
        let owners = Set(leases.filter { $0.key.pid == pid }.map { $0.value.scope })
        leases = leases.filter { $0.key.pid != pid }
        return owners
    }

    func interruptForeground() {
        interruption &+= 1
    }

    func reset() {
        leases.removeAll()
        interruptForeground()
    }

    func withForeground<T>(check: @escaping () throws -> Void, action: (() throws -> Void) async throws -> T) async throws -> T {
        let ticket = UUID()
        let epoch = interruption
        let validate = {
            try check()
            guard epoch == self.interruption else {
                throw ComputerRefusal("ui_unavailable", "The person took over foreground input")
            }
        }
        queue.append(ticket)
        defer { queue.removeAll { $0 == ticket } }
        while true {
            try validate()
            if seat == nil && queue.first == ticket {
                seat = ticket
                defer { seat = nil }
                return try await action(validate)
            }
            try await Task.sleep(nanoseconds: 25_000_000)
        }
    }
}
