import AppKit
import CoreGraphics
import Foundation

let target = Int(CommandLine.arguments[1])!
if CommandLine.arguments.dropFirst(2).first == "activate" {
    guard let application = NSRunningApplication(processIdentifier: pid_t(target)) else { exit(1) }
    application.activate(options: [])
    exit(0)
}
let deadline = Date().addingTimeInterval(35)
while Date() < deadline {
    let rows = CGWindowListCopyWindowInfo(.optionOnScreenOnly, kCGNullWindowID) as? [[String: Any]] ?? []
    if rows.contains(where: {
        ($0[kCGWindowOwnerPID as String] as? Int) == target &&
        ($0[kCGWindowLayer as String] as? Int) == 0 &&
        (($0[kCGWindowBounds as String] as? [String: Double])?["Width"] ?? 0) >= 200
    }) {
        print(ProcessInfo.processInfo.systemUptime)
        exit(0)
    }
    Thread.sleep(forTimeInterval: 0.015)
}
exit(1)
