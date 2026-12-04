import CoreGraphics
import Foundation

let deadline = Date().addingTimeInterval(12)
while Date() < deadline {
    let windows = CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [[String: Any]] ?? []
    let finder = windows.filter {
        ($0[kCGWindowOwnerName as String] as? String) == "Finder" &&
        ($0[kCGWindowLayer as String] as? Int) == 0
    }
    let matching = finder.first { ($0[kCGWindowName as String] as? String) == "Harnessly" }
        ?? finder.first {
            let bounds = $0[kCGWindowBounds as String] as? [String: CGFloat]
            return (bounds?["Width"] ?? 0) >= 635 && (bounds?["Width"] ?? 0) <= 660
                && (bounds?["Height"] ?? 0) >= 385 && (bounds?["Height"] ?? 0) <= 470
        }
    if let id = matching?[kCGWindowNumber as String] as? Int {
        print(id)
        exit(0)
    }
    Thread.sleep(forTimeInterval: 0.15)
}
exit(1)
