import Foundation
import XCTest
@testable import AgentNotch

final class NotchFeedTests: XCTestCase {
    func testCompletionUsesWorkspaceAndOnlyAppearsAfterObservedActivity() throws {
        var feed = NotchFeed()
        let initial = try XCTUnwrap(feed.decode(state("working")))
        XCTAssertEqual(initial.agents.count, 1)
        XCTAssertEqual(initial.agents.first?.id, NotchChatID(workspace: "first", conversation: "chat"))
        XCTAssertNil(initial.completion)

        let next = try XCTUnwrap(feed.decode(state("completed")))
        XCTAssertTrue(next.agents.isEmpty)
        XCTAssertEqual(next.completion?.id, initial.agents.first?.id)
        XCTAssertEqual(next.completion?.duration, 120)
        XCTAssertEqual(feed.decode(state("completed"))?.completion, next.completion)
    }

    private func state(_ status: String) -> Data {
        Data("""
        {
            "spaces": [
                {"id":"first","origin":"https://example.com","chats":[
                    {"conversationId":"chat","title":"A","state":"\(status)","startedAt":100000,"updatedAt":240000,"completedAt":220000}
                ]},
                {"id":"second","origin":"https://example.org","chats":[
                    {"conversationId":"chat","title":"B","state":"completed","updatedAt":230000}
                ]}
            ]
        }
        """.utf8)
    }
}
