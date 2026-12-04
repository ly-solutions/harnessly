import CoreGraphics
import Darwin
import Foundation

// Private posting ABI documented by the Cua driver. The router selects exactly one path per input.
final class ComputerSkyLight {
    private typealias PostToPid = @convention(c) (pid_t, UnsafeMutableRawPointer) -> Void
    private typealias SetLocation = @convention(c) (UnsafeMutableRawPointer, Double, Double) -> Void
    private let library: UnsafeMutableRawPointer
    private let postToPid: PostToPid
    private let setLocation: SetLocation

    init?() {
        guard ProcessInfo.processInfo.environment["HARNESSLY_COMPUTER_SKYLIGHT"] == "1",
              let library = dlopen("/System/Library/PrivateFrameworks/SkyLight.framework/SkyLight", RTLD_LOCAL | RTLD_LAZY) else { return nil }
        guard let post = dlsym(library, "SLEventPostToPid"),
              let locate = dlsym(library, "CGEventSetWindowLocation") else {
            dlclose(library)
            return nil
        }
        self.library = library
        postToPid = unsafeBitCast(post, to: PostToPid.self)
        setLocation = unsafeBitCast(locate, to: SetLocation.self)
    }

    deinit { dlclose(library) }

    func send(_ event: CGEvent, to pid: pid_t, at point: CGPoint) {
        let pointer = Unmanaged.passUnretained(event).toOpaque()
        setLocation(pointer, Double(point.x), Double(point.y))
        postToPid(pid, pointer)
    }
}
