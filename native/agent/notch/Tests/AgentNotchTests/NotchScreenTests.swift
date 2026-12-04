import AppKit
import XCTest
@testable import AgentNotch

final class NotchScreenTests: XCTestCase {
    func testPhysicalNotchUsesBothAuxiliaryAreas() {
        let screen = NotchScreen(
            frame: CGRect(x: -1600, y: 200, width: 1600, height: 1000),
            left: CGRect(x: -1600, y: 1162, width: 680, height: 38),
            right: CGRect(x: -721, y: 1162, width: 721, height: 38),
            topInset: 38
        )
        XCTAssertEqual(screen.notch, CGRect(x: -920, y: 1162, width: 199, height: 38))
        XCTAssertEqual(
            screen.panelFrame(size: CGSize(width: 500, height: 200), topOffset: 0),
            CGRect(x: -1070.5, y: 1000, width: 500, height: 200)
        )
    }

    func testPillIsCenteredOnASecondaryDisplay() {
        let screen = NotchScreen(
            frame: CGRect(x: 1600, y: 100, width: 1920, height: 1080), left: nil, right: nil, topInset: 0
        )
        XCTAssertNil(screen.notch)
        XCTAssertEqual(
            screen.panelFrame(size: CGSize(width: 160, height: 32), topOffset: 6),
            CGRect(x: 2480, y: 1142, width: 160, height: 32)
        )
    }

    @MainActor
    func testFullScreenDetectionUsesDisplayCoordinatesAndFrontWindow() {
        let display = CGRect(x: -1920, y: 100, width: 1920, height: 1080)
        let screen = NotchScreen(frame: display, left: nil, right: nil, topInset: 0)
        let full = CGRect(x: -1920, y: -280, width: 1920, height: 1080)
        XCTAssertTrue(NotchFullScreen(desktopTop: 900, windows: [full]).covers(screen))
        let windowWithMenuBar = CGRect(x: full.minX, y: full.minY + 24, width: full.width, height: full.height - 24)
        XCTAssertFalse(NotchFullScreen(desktopTop: 900, windows: [windowWithMenuBar, full]).covers(screen))
    }
}
