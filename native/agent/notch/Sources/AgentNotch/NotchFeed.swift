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
        for space in state.spaces {
            spaces.append(.init(
                id: space.id, name: space.name ?? URL(string: space.origin)?.host ?? space.origin,
                feedReady: space.feedReady == true && space.online != false
            ))
            guard space.online != false else { continue }
            for chat in space.chats ?? [] {
                let id = NotchChatID(workspace: space.id, conversation: chat.conversationId)
                chats[id] = chat
                if let status = chat.statusText {
                    agents.append(.init(
                        id: id, name: chat.title,
                        status: chat.status ?? (chat.online == false && !chat.needsReply ? "Нет связи с машиной" : status),
                        startedAt: chat.start.map(date(milliseconds:)), progress: chat.progress,
                        needsReply: chat.needsReply,
                        target: chat.machineId.map { DesktopChatTarget(id: id, machine: $0) }
                    ))
                }
                if chat.state == "completed", let old = previous[id], old.statusText != nil {
                    let completedAt = chat.completedAt ?? chat.updatedAt
                    guard completedAt > 0 else { continue }
                    let end = date(milliseconds: completedAt)
                    if end > (finished?.date ?? .distantPast) {
                        finished = .init(
                            id: id, name: chat.title, date: end,
                            duration: old.start.map { max(0, Double(completedAt) - Double($0)) / 1000 }
                        )
                    }
                }
            }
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
            completion: completion
        )
    }

    private func date(milliseconds: Int64) -> Date {
        Date(timeIntervalSince1970: Double(milliseconds) / 1000)
    }

    private struct State: Decodable {
        let spaces: [Space]
        let pendingPermission: Permission?
    }

    private struct Space: Decodable {
        let id: String
        let name: String?
        let origin: String
        let chats: [Chat]?
        let online: Bool?
        let feedReady: Bool?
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
        let status: String?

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
