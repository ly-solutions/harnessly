import Foundation

struct NotchFeed {
    private var previous: [NotchChatID: Chat] = [:]
    private var completion: NotchCompletion?

    mutating func decode(_ data: Data) -> NotchSnapshot? {
        guard let state = try? JSONDecoder().decode(State.self, from: data) else { return nil }

        var spaces: [NotchSpace] = []
        var agents: [NotchAgent] = []
        var chats: [NotchChatID: Chat] = [:]
        var finished: NotchCompletion?
        var unread: [NotchCompletion] = []
        var limits: [NotchLimit] = []
        var inbox: [NotchInboxItem] = []
        var desktopRequests: [NotchDesktopRequest] = []
        var dropTargets: [NotchDropTarget] = []
        for space in state.spaces {
            spaces.append(.init(
                id: space.id, name: space.name ?? URL(string: space.origin)?.host ?? space.origin,
                feedReady: space.feedReady == true && space.online != false
            ))
            // The request-only channel is also available while ordinary device tools are off.
            for request in space.desktopRequests ?? [] where request.kind == "enableDevices" {
                desktopRequests.append(.init(
                    id: .init(workspace: space.id, request: request.requestId),
                    expiresAt: date(milliseconds: request.expiresAt),
                    startedAt: request.startedAt.map(date(milliseconds:))
                ))
            }
            guard space.online != false else { continue }
            limits += (space.limits ?? []).map {
                var limit = $0
                limit.workspaceID = space.id
                return limit
            }
            inbox += (space.inbox ?? []).map {
                var item = $0
                item.workspaceID = space.id
                return item
            }
            for chat in space.chats ?? [] {
                let id = NotchChatID(workspace: space.id, conversation: chat.conversationId)
                if let machine = chat.machineId, let device = space.deviceId {
                    let target = DesktopChatTarget(id: id, machine: machine)
                    if target.url != nil {
                        dropTargets.append(.init(target: target, name: chat.title, provider: chat.provider,
                                                 updatedAt: chat.updatedAt, deviceID: device))
                    }
                }
                chats[id] = chat
                if let status = chat.statusText {
                    let subtitle = chat.online == false && !chat.needsReply ? "Нет связи с машиной" : status
                    agents.append(.init(
                        id: id, name: chat.title, status: subtitle,
                        startedAt: chat.start.map(date(milliseconds:)), progress: chat.progress,
                        needsReply: chat.needsReply,
                        target: chat.machineId.map { DesktopChatTarget(id: id, machine: $0) },
                        provider: chat.provider, model: chat.model,
                        questionID: chat.questionId, permissionID: chat.permissionId, gate: chat.gate,
                        deviceID: space.deviceId, updatedAt: date(milliseconds: chat.updatedAt)
                    ))
                }
                if chat.state == "completed" {
                    let completedAt = chat.completedAt ?? chat.updatedAt
                    guard completedAt > 0 else { continue }
                    let old = previous[id]
                    let item = NotchCompletion(
                        id: id, name: chat.title, date: date(milliseconds: completedAt),
                        duration: (old?.start ?? chat.start).map { max(0, Double(completedAt) - Double($0)) / 1000 },
                        target: chat.machineId.map { DesktopChatTarget(id: id, machine: $0) },
                        answer: chat.result?.answer, artifacts: chat.result?.artifacts ?? [], provider: chat.provider
                    )
                    if chat.unread != false { unread.append(item) }
                    if old?.statusText != nil, item.date > (finished?.date ?? .distantPast) { finished = item }
                }
            }
        }
        let permissionRequests = (state.permissionRequests ?? []).compactMap { request -> NotchDesktopRequest? in
            guard let kind = NotchDesktopRequest.Permission(rawValue: request.kind),
                  UUID(uuidString: request.requestId) != nil,
                  let device = state.spaces.first(where: { $0.id == request.workspaceId })?.deviceId, device.hasPrefix("dv_")
            else { return nil }
            return .init(
                id: .init(workspace: request.workspaceId, request: request.requestId),
                expiresAt: date(milliseconds: request.expiresAt),
                startedAt: request.startedAt.map(date(milliseconds:)),
                kind: .permission(kind: kind, device: device, target: request.target, reason: request.reason)
            )
        }
        previous = chats
        if let finished { completion = finished }
        let permissions = state.pendingPermission.map { request in
            NotchPermission(
                id: request.workspaceId, name: request.title,
                startedAt: date(milliseconds: request.startedAt)
            )
        }
        return NotchSnapshot(
            spaces: spaces, agents: agents, permissions: permissions.map { [$0] } ?? [],
            completion: completion, unreadCompletions: unread.sorted { $0.date > $1.date },
            limits: limits, inbox: inbox.sorted { $0.at > $1.at },
            desktopRequests: (permissionRequests + desktopRequests).sorted {
                ($0.startedAt ?? .distantPast) > ($1.startedAt ?? .distantPast)
            },
            dropTargets: dropTargets.sorted { $0.updatedAt > $1.updatedAt }
        )
    }

    private func date(milliseconds: Int64) -> Date {
        Date(timeIntervalSince1970: Double(milliseconds) / 1000)
    }

    private struct State: Decodable {
        let spaces: [Space]
        let pendingPermission: Permission?
        let permissionRequests: [DevicePermissionRequest]?
    }

    private struct DevicePermissionRequest: Decodable {
        let workspaceId: String
        let requestId: String
        let kind: String
        let target: String
        let reason: String
        let startedAt: Int64?
        let expiresAt: Int64
    }

    private struct Space: Decodable {
        let id: String
        let name: String?
        let origin: String
        let deviceId: String?
        let chats: [Chat]?
        let online: Bool?
        let feedReady: Bool?
        let limits: [NotchLimit]?
        let inbox: [NotchInboxItem]?
        let desktopRequests: [DesktopRequest]?
    }

    private struct DesktopRequest: Decodable {
        let requestId: String
        let kind: String
        let startedAt: Int64?
        let expiresAt: Int64
    }

    private struct Chat: Decodable {
        let conversationId: String
        let machineId: String?
        let title: String
        let state: String
        let startedAt: Int64?
        let updatedAt: Int64
        let completedAt: Int64?
        let progress: Double?
        let online: Bool?
        let unread: Bool?
        let provider: String?
        let model: String?
        let questionId: String?
        let permissionId: String?
        let result: Result?
        let gate: NotchGate?

        var start: Int64? {
            guard let startedAt, startedAt > 0 else { return nil }
            return startedAt
        }

        var needsReply: Bool { state == "question" || state == "permission" || state == "plan" }

        var statusText: String? {
            switch state {
            case "starting": "Запускается"
            case "working": "Работает"
            case "question": "Ждёт ответа"
            case "permission": "Нужно разрешение"
            case "plan": "Ждёт согласования плана"
            default: nil
            }
        }
    }

    private struct Result: Decodable {
        let answer: String?
        let artifacts: [NotchArtifact]?
    }

    private struct Permission: Decodable {
        let workspaceId: String
        let kind: String
        let startedAt: Int64

        var title: String {
            switch kind {
            case "files": "Доступ к файлам"
            case "browser": "Доступ к браузеру"
            case "computer", "computerUse": "Доступ к Computer use"
            default: "Запрос доступа"
            }
        }
    }
}
