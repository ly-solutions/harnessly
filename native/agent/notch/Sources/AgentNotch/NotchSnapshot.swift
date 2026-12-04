import AppKit

struct NotchSpace: Equatable, Identifiable {
    let id: String
    let name: String
    var feedReady = false
}

struct NotchChatID: Equatable, Hashable {
    let workspace: NotchSpace.ID
    let conversation: String
}

struct DesktopChatTarget: Equatable {
    let id: NotchChatID
    let machine: String

    var url: URL? {
        guard UUID(uuidString: id.workspace) != nil, !id.conversation.isEmpty, !machine.isEmpty else { return nil }
        var route = URLComponents()
        route.scheme = "harnessly"
        route.host = "open-workspace"
        route.queryItems = [
            URLQueryItem(name: "workspaceId", value: id.workspace),
            URLQueryItem(name: "machineId", value: machine),
            URLQueryItem(name: "conversationId", value: id.conversation),
        ]
        return route.url
    }
}

struct NotchAgent: Equatable, Identifiable {
    let id: NotchChatID
    let name: String
    let status: String
    let startedAt: Date?
    let progress: Double?
    var needsReply = false
    var target: DesktopChatTarget? = nil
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

    var workingCount: Int { Set(agents.map(\.id)).union(computerUse.map(\.id)).count }
    var waitingCount: Int { agents.filter(\.needsReply).count + permissions.count }

    var computerProgress: Double? {
        guard let id = computerUse.first?.id, let value = agents.first(where: { $0.id == id })?.progress,
              value.isFinite else { return nil }
        return max(0, min(1, value))
    }

    func spaceName(_ id: NotchSpace.ID) -> String {
        spaces.first(where: { $0.id == id })?.name ?? ""
    }
}

enum NotchScene: CaseIterable {
    case idle, working, agents, reply, computer

    var wingWidth: CGFloat {
        switch self {
        case .idle: 0
        case .working: 46
        case .agents: 34
        case .computer: 44
        case .reply: 30
        }
    }
}

struct NotchPeek: Equatable {
    enum Kind { case completion, reply }

    let kind: Kind
    let title: String
    let subtitle: String
}
