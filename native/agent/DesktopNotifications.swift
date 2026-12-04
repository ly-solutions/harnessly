import AppKit
import UserNotifications

struct DesktopChatState: Decodable {
    let conversationId: String
    let machineId: String
    let title: String
    let state: String
    let startedAt: Int64
    let updatedAt: Int64
    let completedAt: Int64
    let unread: Bool
    let online: Bool

    var notice: (kind: String, at: Int64, body: String)? {
        switch state {
        case "question", "permission", "plan":
            return ("attention", startedAt, "Нужен ответ")
        case "completed" where unread && completedAt > 0:
            return ("complete", completedAt, "Агент закончил работу")
        default:
            return nil
        }
    }
}

@MainActor
final class DesktopNotifications: NSObject, UNUserNotificationCenterDelegate {
    private let center = UNUserNotificationCenter.current()
    // Latest arrivals are tracked even while the workspace's notifications are off.
    private var seen: [String: Set<String>] = [:]

    func install() {
        center.delegate = self
    }

    func enabled(_ workspace: String) -> Bool {
        UserDefaults.standard.bool(forKey: "chat-notifications." + workspace)
    }

    func toggle(_ workspace: String, onChange: @escaping () -> Void) {
        if enabled(workspace) {
            UserDefaults.standard.removeObject(forKey: "chat-notifications." + workspace)
            onChange()
            return
        }
        center.requestAuthorization(options: [.alert, .sound, .badge]) { granted, _ in
            DispatchQueue.main.async {
                if granted {
                    UserDefaults.standard.set(true, forKey: "chat-notifications." + workspace)
                } else {
                    let alert = NSAlert()
                    alert.messageText = "macOS не разрешила уведомления Harnessly"
                    alert.informativeText = "Проверьте Harnessly в разделе «Уведомления» Системных настроек."
                    NSApp.activate(ignoringOtherApps: true)
                    alert.runModal()
                }
                onChange()
            }
        }
    }

    func update(workspace: String, chats: [DesktopChatState], ready: Bool, online: Bool) {
        guard ready, online else { return }
        var previous = seen[workspace]
        let first = previous == nil
        if previous == nil { previous = [] }
        var current = Set<String>()
        for chat in chats {
            guard let notice = chat.notice, notice.at > 0 else { continue }
            let key = [workspace, chat.machineId, chat.conversationId, notice.kind, String(notice.at)].joined(separator: "/")
            current.insert(key)
            guard !first, enabled(workspace), !previous!.contains(key) else { continue }
            let content = UNMutableNotificationContent()
            content.title = chat.title.isEmpty ? "Harnessly" : chat.title
            content.body = notice.body
            content.sound = .default
            content.userInfo = [
                "workspaceId": workspace,
                "machineId": chat.machineId,
                "conversationId": chat.conversationId,
            ]
            center.add(UNNotificationRequest(identifier: key, content: content, trigger: nil)) { _ in }
        }
        // Keep old keys through a dropped or reordered snapshot. Limit memory for a long-lived login item.
        previous!.formUnion(current)
        seen[workspace] = previous!.count <= 2048 ? previous! : current
    }

    func removeWorkspace(_ workspace: String) {
        seen.removeValue(forKey: workspace)
        UserDefaults.standard.removeObject(forKey: "chat-notifications." + workspace)
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse,
        withCompletionHandler completionHandler: @escaping () -> Void
    ) {
        let data = response.notification.request.content.userInfo
        guard response.actionIdentifier == UNNotificationDefaultActionIdentifier,
              let workspace = data["workspaceId"] as? String, UUID(uuidString: workspace) != nil,
              let machine = data["machineId"] as? String, let conversation = data["conversationId"] as? String
        else {
            completionHandler()
            return
        }
        var route = URLComponents()
        route.scheme = "harnessly"
        route.host = "open-workspace"
        route.queryItems = [
            URLQueryItem(name: "workspaceId", value: workspace),
            URLQueryItem(name: "machineId", value: machine),
            URLQueryItem(name: "conversationId", value: conversation),
        ]
        let target = route.url
        DispatchQueue.main.async {
            if let target { NSWorkspace.shared.open(target) }
            completionHandler()
        }
    }
}
