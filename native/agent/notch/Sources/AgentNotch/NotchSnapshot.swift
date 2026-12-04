import AppKit

struct NotchSpace: Equatable, Identifiable {
    let id: String
    let name: String
}

struct NotchChatID: Equatable, Hashable {
    let workspace: NotchSpace.ID
    let conversation: String
}

struct NotchAgent: Equatable, Identifiable {
    let id: NotchChatID
    let name: String
    let status: String
    let startedAt: Date?
    let progress: Double?
    var needsReply = false
}

struct NotchPermission: Equatable, Identifiable {
    let id: NotchSpace.ID
    let name: String
    let startedAt: Date
}

struct NotchComputerUse: Equatable, Identifiable {
    let id: NotchChatID
    let label: String
    let application: String
    let color: NSColor
}

struct NotchCompletion: Equatable {
    let id: NotchChatID
    let name: String
    let date: Date
}

// The Agent publishes in-memory snapshots as its sources change.
struct NotchSnapshot: Equatable {
    var spaces: [NotchSpace] = []
    var agents: [NotchAgent] = []
    var permissions: [NotchPermission] = []
    var computerUse: [NotchComputerUse] = []
    var completion: NotchCompletion?

    var scene: NotchScene {
        if !permissions.isEmpty || agents.contains(where: \.needsReply) { return .reply }
        if !computerUse.isEmpty { return .computer }
        if completion != nil { return .complete }
        switch agents.count {
        case 0: return .idle
        case 1: return .working
        default: return .agents
        }
    }

    var activeCount: Int {
        let working = Set(agents.filter { !$0.needsReply }.map(\.id))
        return working.union(computerUse.map(\.id)).count
    }

    func spaceName(_ id: NotchSpace.ID) -> String {
        spaces.first(where: { $0.id == id })?.name ?? ""
    }
}

enum NotchScene: CaseIterable {
    case idle, working, agents, reply, computer, complete

    var wingWidth: CGFloat {
        switch self {
        case .idle: 0
        case .working, .agents: 58
        case .reply: 118
        case .computer: 96
        case .complete: 150
        }
    }
}
