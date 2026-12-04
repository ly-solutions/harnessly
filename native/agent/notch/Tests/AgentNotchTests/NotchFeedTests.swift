import Foundation
import XCTest
@testable import AgentNotch

final class NotchFeedTests: XCTestCase {
    func testShortcutSelectsTheNewestWaitingChatOrDeviceRequest() {
        let chat = NotchChatID(workspace: "work", conversation: "tab-chat")
        let older = NotchChatID(workspace: "work", conversation: "tab-older")
        let at = Date(timeIntervalSince1970: 100)
        var snapshot = NotchSnapshot(agents: [
            .init(id: older, name: "Older", status: "Ждёт ответа", startedAt: nil, progress: nil,
                  needsReply: true, updatedAt: at.addingTimeInterval(-1)),
            .init(id: chat, name: "Newer", status: "Ждёт ответа", startedAt: nil, progress: nil,
                  needsReply: true, updatedAt: at)
        ])
        XCTAssertEqual(snapshot.latestWaitingSurface, .chat(chat))
        let request = NotchDesktopRequest.ID(workspace: "work", request: "request")
        snapshot.desktopRequests = [
            .init(id: request, expiresAt: at.addingTimeInterval(60), startedAt: at.addingTimeInterval(1))
        ]
        XCTAssertEqual(snapshot.latestWaitingSurface, .request(request))
        XCTAssertEqual(NotchSnapshot().latestWaitingSurface, .widget(.agents))
    }

    func testDevicePermissionUsesItsOwnWorkspaceAndPairedDevice() throws {
        var feed = NotchFeed()
        let json = Data("""
        {"spaces":[
          {"id":"work","origin":"https://example.com","deviceId":"dv_work"},
          {"id":"personal","origin":"https://example.org","deviceId":"dv_personal"}
        ],"permissionRequests":[
          {"workspaceId":"personal","requestId":"10000000-0000-4000-8000-000000000001",
           "kind":"files","expiresAt":86400000,"target":"Documents","reason":"Чтение файла"},
          {"workspaceId":"unknown","requestId":"10000000-0000-4000-8000-000000000002",
           "kind":"browser","expiresAt":86400000,"target":"","reason":""}
        ]}
        """.utf8)

        let snapshot = try XCTUnwrap(feed.decode(json))
        let request = try XCTUnwrap(snapshot.desktopRequests.first)
        XCTAssertEqual(snapshot.desktopRequests.count, 1)
        XCTAssertEqual(request.id.workspace, "personal")
        XCTAssertEqual(request.kind, .permission(kind: .files, device: "dv_personal",
                                                 target: "Documents", reason: "Чтение файла"))
        XCTAssertTrue(request.isPermission)
    }

    func testQuestionRequiresAnAnswerForEachItemAndRejectsCrossedOptions() {
        let question = NotchQuestion(
            target: .init(id: .init(workspace: "test", conversation: "tab-chat"), machine: "mac"),
            gate: .init(id: "q:test", items: [
                .init(text: "First", multi: false, options: [.init(id: "0", label: "Yes", scope: nil)]),
                .init(text: "Second", multi: true, options: [.init(id: "0", label: "Yes", scope: nil)])
            ]), deviceID: "dv_test"
        )
        XCTAssertFalse(question.acceptsOneClick)
        XCTAssertTrue(question.accepts([.init(i: 0, choices: [0]), .init(i: 1, choices: [], text: "Other")]))
        XCTAssertFalse(question.accepts([.init(i: 0, choices: [0])]))
        XCTAssertFalse(question.accepts([.init(i: 0, choices: [1]), .init(i: 1, choices: [0])]))
        XCTAssertFalse(question.accepts([.init(i: 0, choices: [0], text: "Other"), .init(i: 1, choices: [0])]))
        XCTAssertFalse(question.accepts([.init(i: 0, choices: [0]), .init(i: 1, choices: [0, 0])]))
    }

    func testCompletionUsesWorkspaceAndOnlyAppearsAfterObservedActivity() throws {
        var feed = NotchFeed()
        let initial = try XCTUnwrap(feed.decode(state("working")))
        XCTAssertEqual(initial.agents.count, 1)
        XCTAssertEqual(initial.agents.first?.id, NotchChatID(workspace: "first", conversation: "chat"))
        XCTAssertEqual(initial.agents.first?.target?.machine, "machine-1")
        XCTAssertEqual(initial.agents.first?.provider, "codex")
        XCTAssertEqual(initial.agents.first?.model, "gpt-6.2-sol")
        XCTAssertEqual(initial.agents.first?.status, "Работает")
        XCTAssertNil(initial.completion)

        let next = try XCTUnwrap(feed.decode(state("completed")))
        XCTAssertTrue(next.agents.isEmpty)
        XCTAssertEqual(next.completion?.id, initial.agents.first?.id)
        XCTAssertEqual(next.completion?.duration, 120)
        XCTAssertEqual(next.completion?.answer, "Готово")
        XCTAssertEqual(next.completion?.artifacts.first?.title, "Сводка")
        XCTAssertEqual(feed.decode(state("completed"))?.completion, next.completion)
    }

    func testChatTargetEncodesIdentifiersIntoOneWorkspaceRoute() throws {
        let workspace = "8716A191-F973-472A-BC40-86595C8DF27A"
        let target = DesktopChatTarget(id: .init(workspace: workspace, conversation: "chat & conversationId=other"),
                                     machine: "machine#1")
        let url = try XCTUnwrap(target.url)
        let route = try XCTUnwrap(URLComponents(url: url, resolvingAgainstBaseURL: false))
        XCTAssertEqual(route.scheme, "harnessly")
        XCTAssertEqual(route.host, "open-workspace")
        XCTAssertEqual(route.queryItems, [
            URLQueryItem(name: "workspaceId", value: workspace),
            URLQueryItem(name: "machineId", value: "machine#1"),
            URLQueryItem(name: "conversationId", value: "chat & conversationId=other"),
        ])
        XCTAssertNil(DesktopChatTarget(id: .init(workspace: "other", conversation: "chat"), machine: "machine").url)
    }

    func testOptInArrivesEvenWhenTheToolsChannelIsOffline() throws {
        var feed = NotchFeed()
        let json = Data("""
        {"spaces":[{"id":"work","origin":"https://example.com","online":false,"desktopRequests":[
          {"requestId":"aaaaaaaaaaaaaaaaaaaa","kind":"enableDevices","expiresAt":86400000},
          {"requestId":"bbbbbbbbbbbbbbbbbbbb","kind":"openMacApp","expiresAt":86400000}
        ]}]}
        """.utf8)

        let snapshot = try XCTUnwrap(feed.decode(json))
        let request = try XCTUnwrap(snapshot.desktopRequests.first)
        XCTAssertEqual(snapshot.desktopRequests.count, 1)
        XCTAssertEqual(request.id, .init(workspace: "work", request: "aaaaaaaaaaaaaaaaaaaa"))
        XCTAssertEqual(request.expiresAt, Date(timeIntervalSince1970: 86400))
        XCTAssertEqual(snapshot.waitingCount, 1)
        XCTAssertEqual(snapshot.leftWidgets.first, .question)
    }

    private func state(_ status: String) -> Data {
        Data("""
        {
            "spaces": [
                {"id":"first","origin":"https://example.com","chats":[
                    {"conversationId":"chat","machineId":"machine-1","title":"A","state":"\(status)","startedAt":100000,"updatedAt":240000,
                     "completedAt":220000,"provider":"codex","model":"gpt-6.2-sol",
                     "result":{"answer":"Готово","artifacts":[{"kind":"doc","title":"Сводка"}]}}
                ]},
                {"id":"second","origin":"https://example.org","chats":[
                    {"conversationId":"chat","title":"B","state":"completed","updatedAt":230000}
                ]}
            ]
        }
        """.utf8)
    }
}
