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

struct NotchStep: Equatable {
    let label: String
    let at: Date
}

struct NotchAgent: Equatable, Identifiable {
    let id: NotchChatID
    let name: String
    let status: String
    let startedAt: Date?
    let progress: Double?
    var needsReply = false
    var target: DesktopChatTarget? = nil
    var provider: String? = nil
    var model: String? = nil
    var steps: [NotchStep] = []
    var about: String? = nil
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

struct NotchCompletion: Equatable, Identifiable {
    let id: NotchChatID
    let name: String
    let date: Date
    var duration: TimeInterval? = nil
    var target: DesktopChatTarget? = nil
}

struct NotchMeeting: Equatable {
    let title: String
    let start: Date
    let end: Date
    let url: URL?
}


// The Agent publishes in-memory snapshots as its sources change.
struct NotchSnapshot: Equatable {
    var spaces: [NotchSpace] = []
    var agents: [NotchAgent] = []
    var permissions: [NotchPermission] = []
    var computerUse: [NotchComputerUse] = []
    var completion: NotchCompletion?

    var unreadCompletions: [NotchCompletion] = []
    var meeting: NotchMeeting?

    var leftWidgets: [NotchWidget] {
        var items: [NotchWidget] = []
        if waitingCount > 0 { items.append(.question) }
        if !computerUse.isEmpty { items.append(.computer) }
        if !agents.isEmpty { items.append(.agents) }
        return items
    }

    var rightWidgets: [NotchWidget] {
        var items: [NotchWidget] = []
        if !unreadCompletions.isEmpty { items.append(.completed) }
        if meeting != nil { items.append(.meeting) }
        return items
    }

    var workingCount: Int { Set(agents.map(\.id)).union(computerUse.map(\.id)).count }
    var waitingCount: Int { agents.filter(\.needsReply).count + permissions.count }

    func spaceName(_ id: NotchSpace.ID) -> String {
        spaces.first(where: { $0.id == id })?.name ?? ""
    }
}

enum NotchZone: Equatable {
    case left, center, right
}

enum NotchWidget: Hashable {
    case agents, question, computer, completed, meeting

    var wingWidth: CGFloat {
        switch self {
        case .agents: 126
        case .question: 94
        case .computer: 98
        case .completed: 100
        case .meeting: 108
        }
    }

    var height: CGFloat {
        switch self {
        case .agents: 344
        case .question: 156
        case .computer: 176
        case .completed: 146
        case .meeting: 118
        }
    }
}

enum NotchSurface: Hashable {
    case widget(NotchWidget)
    case chat(NotchChatID)

    var height: CGFloat {
        switch self {
        case .widget(let widget): widget.height
        case .chat: 318
        }
    }

    var width: CGFloat {
        switch self {
        case .widget(.agents), .chat: 440
        case .widget: 400
        }
    }
}

struct NotchPeek: Equatable {
    enum Kind { case completion, reply }

    let kind: Kind
    let title: String
    let subtitle: String
}
