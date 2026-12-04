import AVFoundation
import Foundation

// CEF's media permission callback runs on the browser UI thread. Always
// complete there, including when AVFoundation uses a private queue.
@_cdecl("harnessly_authorize_microphone")
public func authorizeMicrophone(
    _ context: UnsafeMutableRawPointer,
    _ complete: @escaping @convention(c) (UnsafeMutableRawPointer, Bool) -> Void
) {
    switch AVCaptureDevice.authorizationStatus(for: .audio) {
    case .authorized:
        complete(context, true)
    case .notDetermined:
        AVCaptureDevice.requestAccess(for: .audio) { granted in
            DispatchQueue.main.async { complete(context, granted) }
        }
    default:
        complete(context, false)
    }
}
