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
    var icon: NSImage? = nil
}

struct NotchCompletion: Equatable {
    let id: NotchChatID
    let name: String
    let date: Date
    var duration: TimeInterval? = nil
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
        switch agents.count {
        case 0: return .idle
        case 1: return .working
        default: return .agents
        }
    }

    func spaceName(_ id: NotchSpace.ID) -> String {
        spaces.first(where: { $0.id == id })?.name ?? ""
    }
}

enum NotchScene: CaseIterable {
    case idle, working, agents, reply, computer
}

struct NotchPeek: Equatable {
    enum Kind { case completion, reply }

    let kind: Kind
    let title: String
    let subtitle: String
}
