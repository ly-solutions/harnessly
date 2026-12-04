import AppKit

struct NotchSpace: Equatable, Identifiable {
    let id: String
    let name: String
    var feedReady = false
}

struct NotchChatID: Equatable, Hashable, Sendable {
    let workspace: NotchSpace.ID
    let conversation: String
}

struct NotchGateDraft {
    let gateID: String
    let item: Int
    let optionID: String
}

struct DesktopChatTarget: Equatable, Sendable {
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

struct NotchGate: Decodable, Equatable, Sendable {
    struct Item: Decodable, Equatable, Sendable {
        struct Option: Decodable, Equatable, Sendable {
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

struct NotchItemAnswer: Encodable, Equatable, Sendable {
    let i: Int
    let choices: [Int]
    var text: String? = nil
}

struct NotchQuestion: Equatable, Identifiable, Sendable {
    struct ID: Hashable, Sendable {
        let target: NotchChatID
        let machine: String
        let device: String
        let gate: String
    }

    let target: DesktopChatTarget
    let gate: NotchGate
    let deviceID: String

    var id: ID { .init(target: target.id, machine: target.machine, device: deviceID, gate: gate.id) }
    var acceptsOneClick: Bool { gate.items.count == 1 && gate.items.first?.multi == false }

    func accepts(_ answers: [NotchItemAnswer]) -> Bool {
        guard answers.count == gate.items.count, (1...4).contains(answers.count) else { return false }
        return zip(gate.items, answers).enumerated().allSatisfy { index, pair in
            let (item, answer) = pair
            guard answer.i == index else { return false }
            if let text = answer.text {
                return answer.choices.isEmpty && !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    && text.unicodeScalars.count <= 2000 && !text.utf8.contains(0)
            }
            return !answer.choices.isEmpty && (item.multi || answer.choices.count == 1)
                && answer.choices == Array(Set(answer.choices)).sorted()
                && answer.choices.allSatisfy { item.options.indices.contains($0) }
        }
    }
}

enum NotchAnswerStatus: Equatable {
    case sending, accepted, unconfirmed
}

typealias NotchAnswerHandler =
    @MainActor (NotchQuestion, [NotchItemAnswer], UUID, @escaping (Bool) -> Void) -> Void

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
    var deviceID: String? = nil
    var updatedAt: Date? = nil

    var question: NotchQuestion? {
        guard needsReply, let target, target.url != nil, let gate, gate.id == questionID, gate.id.hasPrefix("q:"),
              !gate.items.isEmpty, let deviceID, deviceID.hasPrefix("dv_") else { return nil }
        return .init(target: target, gate: gate, deviceID: deviceID)
    }
}

struct NotchPermission: Equatable, Identifiable {
    let id: NotchSpace.ID
    let name: String
    let startedAt: Date
}

struct NotchDesktopRequest: Equatable, Identifiable, Sendable {
    struct ID: Hashable, Sendable {
        let workspace: NotchSpace.ID
        let request: String
    }

    enum Kind: Equatable, Sendable {
        case enableMac
        case permission(kind: Permission, device: String, target: String, reason: String)
    }

    enum Permission: String, Decodable, Sendable {
        case files, computerUse, browser

        var title: String {
            switch self {
            case .files: "Разрешить доступ к файлам?"
            case .computerUse: "Разрешить управление Маком?"
            case .browser: "Разрешить доступ к браузеру?"
            }
        }
    }

    let id: ID
    let expiresAt: Date
    var startedAt: Date? = nil
    var kind = Kind.enableMac
    var status = Status.ready

    enum Status: Equatable, Sendable { case ready, submitting, failed, handled }

    var title: String {
        switch kind {
        case .enableMac: "Включить доступ агентов к твоему Маку"
        case .permission(let permission, _, _, _): permission.title
        }
    }

    var isPermission: Bool {
        if case .permission = kind { return true }
        return false
    }
}

enum NotchDesktopDecision: String {
    case allow, deny
}

typealias NotchDesktopDecisionHandler =
    @MainActor (NotchDesktopRequest, NotchDesktopDecision, @escaping (Bool) -> Void) -> Void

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
    var limits: [NotchLimit] = []
    var inbox: [NotchInboxItem] = []
    var desktopRequests: [NotchDesktopRequest] = []

    var update: NotchUpdate?
    var answers: [NotchQuestion.ID: NotchAnswerStatus] = [:]
    var dropTargets: [NotchDropTarget] = []
    var fileDrop: NotchDropState?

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
    var waitingCount: Int { agents.filter(\.needsReply).count + permissions.count + desktopRequests.count }

    var latestWaitingSurface: NotchSurface {
        let chat = agents.filter(\.needsReply).max {
            ($0.updatedAt ?? .distantPast) < ($1.updatedAt ?? .distantPast)
        }
        let request = desktopRequests.max {
            ($0.startedAt ?? .distantPast) < ($1.startedAt ?? .distantPast)
        }
        if let request, chat == nil || (request.startedAt ?? .distantPast) >= (chat?.updatedAt ?? .distantPast) {
            return .request(request.id)
        }
        if let chat { return .chat(chat.id) }
        return .widget(.agents)
    }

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
    case request(NotchDesktopRequest.ID)
    case fileDrop

    var width: CGFloat {
        switch self {
        case .widget(.agents), .widget(.inbox), .chat: 460
        case .widget, .request: 400
        case .fileDrop: 420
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
