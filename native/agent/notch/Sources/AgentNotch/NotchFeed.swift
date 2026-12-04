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
        var meeting: NotchMeeting?
        for space in state.spaces {
            spaces.append(.init(
                id: space.id, name: space.name ?? URL(string: space.origin)?.host ?? space.origin,
                feedReady: space.feedReady == true && space.online != false
            ))
            guard space.online != false else { continue }
            if let call = space.meeting, call.end > call.start {
                let item = NotchMeeting(title: call.title, start: date(milliseconds: call.start),
                                        end: date(milliseconds: call.end), url: call.url)
                if item.start < (meeting?.start ?? .distantFuture) { meeting = item }
            }
            for chat in space.chats ?? [] {
                let id = NotchChatID(workspace: space.id, conversation: chat.conversationId)
                chats[id] = chat
                if let status = chat.statusText {
                    let steps = (chat.steps ?? []).suffix(4).map {
                        NotchStep(label: $0.label, at: date(milliseconds: $0.at))
                    }
                    let started = chat.start.map(date(milliseconds:))
                    let current = steps.last.flatMap { step in
                        step.at >= (started ?? .distantPast) ? step.label : nil
                    }
                    let subtitle: String
                    if chat.needsReply {
                        subtitle = chat.status ?? status
                    } else if chat.online == false {
                        subtitle = "Нет связи с машиной"
                    } else {
                        subtitle = chat.status ?? current ?? status
                    }
                    agents.append(.init(
                        id: id, name: chat.title, status: subtitle,
                        startedAt: started, progress: chat.progress,
                        needsReply: chat.needsReply,
                        target: chat.machineId.map { DesktopChatTarget(id: id, machine: $0) },
                        provider: chat.provider, model: chat.model, steps: steps
                    ))
                }
                if chat.state == "completed" {
                    let completedAt = chat.completedAt ?? chat.updatedAt
                    guard completedAt > 0 else { continue }
                    let old = previous[id]
                    let item = NotchCompletion(
                        id: id, name: chat.title, date: date(milliseconds: completedAt),
                        duration: (old?.start ?? chat.start).map { max(0, Double(completedAt) - Double($0)) / 1000 },
                        target: chat.machineId.map { DesktopChatTarget(id: id, machine: $0) }
                    )
                    if chat.unread != false { unread.append(item) }
                    if old?.statusText != nil, item.date > (finished?.date ?? .distantPast) { finished = item }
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
            completion: completion, unreadCompletions: unread.sorted { $0.date > $1.date }, meeting: meeting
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
        let meeting: Meeting?
    }

    private struct Meeting: Decodable {
        let title: String
        let start: Int64
        let end: Int64
        let url: URL?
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
        let status: String?
        let provider: String?
        let model: String?
        let steps: [Step]?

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

    private struct Step: Decodable {
        let label: String
        let at: Int64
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
