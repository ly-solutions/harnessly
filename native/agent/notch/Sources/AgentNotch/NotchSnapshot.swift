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

struct NotchGateDraft {
    let gateID: String
    let item: Int
    let optionID: String
}

struct DesktopChatTarget: Equatable {
    let id: NotchChatID
    let machine: String

    var url: URL? { url(draft: nil) }

    func url(draft: NotchGateDraft?) -> URL? {
        guard UUID(uuidString: id.workspace) != nil, !id.conversation.isEmpty, !machine.isEmpty else { return nil }
        var route = URLComponents()
        route.scheme = "harnessly"
        route.host = "open-workspace"
        route.queryItems = [
            URLQueryItem(name: "workspaceId", value: id.workspace),
            URLQueryItem(name: "machineId", value: machine),
            URLQueryItem(name: "conversationId", value: id.conversation),
        ]
        if let draft {
            route.queryItems?.append(contentsOf: [
                URLQueryItem(name: "gateId", value: draft.gateID),
                URLQueryItem(name: "gateItem", value: String(draft.item)),
                URLQueryItem(name: "gateOption", value: draft.optionID)
            ])
        }
        return route.url
    }
}

struct NotchGate: Decodable, Equatable {
    struct Item: Decodable, Equatable {
        struct Option: Decodable, Equatable {
            let id: String
            let label: String
            let scope: String?
        }

        let text: String
        let multi: Bool
        let options: [Option]
    }

    let id: String
    let items: [Item]
}

struct NotchArtifact: Decodable, Equatable {
    let kind: String
    let title: String
    let url: URL?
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
    var questionID: String? = nil
    var permissionID: String? = nil
    var gate: NotchGate? = nil
    var about: String? = nil
}

struct NotchPermission: Equatable, Identifiable {
    let id: NotchSpace.ID
    let name: String
    let startedAt: Date
}

struct NotchApplicationInfo {
    let name: String
    let icon: NSImage?

    @MainActor
    static func resolve(_ bundleID: String) -> NotchApplicationInfo {
        let running = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID).first
        let location = NSWorkspace.shared.urlForApplication(withBundleIdentifier: bundleID)
        let name = running?.localizedName ?? location?.deletingPathExtension().lastPathComponent ?? bundleID
        let icon = running?.icon ?? location.map { NSWorkspace.shared.icon(forFile: $0.path) }
        return NotchApplicationInfo(name: name, icon: icon)
    }
}

enum NotchComputerActivity: String {
    case click
    case type
}

struct NotchComputerUse: Equatable, Identifiable {
    let id: NotchChatID
    let label: String
    let application: String
    let color: NSColor
    var icon: NSImage? = nil
    var activity: NotchComputerActivity? = nil
}

struct NotchCompletion: Equatable, Identifiable {
    let id: NotchChatID
    let name: String
    let date: Date
    var duration: TimeInterval? = nil
    var target: DesktopChatTarget? = nil
    var answer: String? = nil
    var artifacts: [NotchArtifact] = []
    var provider: String? = nil
}

struct NotchMeeting: Equatable {
    let title: String
    let start: Date
    let end: Date
    let url: URL?
}


struct NotchLimit: Decodable, Equatable {
    let machineId: String
    let provider: String
    let model: String?
    let window: String
    let usedPct: Double
    let resetsAt: Int64
    var workspaceID: String? = nil

    var remainingPct: Double { 100 - usedPct }
}

struct NotchInboxItem: Decodable, Equatable {
    let id: String
    let kind: String
    let title: String
    let text: String?
    let url: URL?
    let at: Int64
    var workspaceID: String? = nil
}
struct NotchUpdate: Decodable, Equatable, Sendable {
    let version: String
    let note: String
}

enum NotchUpdateAction: String {
    case restart, onQuit, dismiss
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
    var limits: [NotchLimit] = []
    var inbox: [NotchInboxItem] = []

    var update: NotchUpdate?

    var leftWidgets: [NotchWidget] {
        var items: [NotchWidget] = []
        if waitingCount > 0 { items.append(.question) }
        if !computerUse.isEmpty { items.append(.computer) }
        if compactInbox != nil { items.append(.inbox) }
        if !agents.isEmpty { items.append(.agents) }
        return items
    }

    var rightWidgets: [NotchWidget] {
        var items = leftWidgets.filter { $0 != .agents }
        if highestLimit?.usedPct ?? 0 >= 80 { items.append(.limits) }
        if !agents.isEmpty { items.append(.agents) }
        return items
    }

    var compactInbox: NotchInboxItem? {
        inbox.first { $0.kind == "urgent" } ?? inbox.first { $0.kind == "comment" }
    }

    var highestLimit: NotchLimit? { limits.max { $0.usedPct < $1.usedPct } }

    var workingCount: Int { Set(agents.map(\.id)).union(computerUse.map(\.id)).count }
    var waitingCount: Int { agents.filter(\.needsReply).count + permissions.count }

    func spaceName(_ id: NotchSpace.ID) -> String {
        spaces.first(where: { $0.id == id })?.name ?? ""
    }
}

enum NotchZone: Equatable {
    case left, center, right
}

enum NotchTab: String, Hashable, CaseIterable {
    case agents = "Агенты"
    case inbox = "Входящие"
    case completed = "Готово"
}

enum NotchWidget: Hashable {
    case agents, question, computer, inbox, limits
}

enum NotchSurface: Hashable {
    case widget(NotchWidget)
    case chat(NotchChatID)

    var width: CGFloat {
        switch self {
        case .widget(.agents), .widget(.inbox), .chat: 460
        case .widget: 400
        }
    }
}

struct NotchPeek: Equatable {
    enum Kind { case completion, reply, inbox }

    let kind: Kind
    let title: String
    let subtitle: String
    var item: NotchInboxItem? = nil
    var agentID: NotchChatID? = nil

    var width: CGFloat {
        switch kind {
        case .reply: 360
        case .inbox: item?.kind == "access_decision" ? 430 : 420
        case .completion: 420
        }
    }
}
