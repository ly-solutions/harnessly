import CoreGraphics
import ScreenCaptureKit

func captureComputerWindow(_ window: SCWindow, crop: CGRect? = nil) async throws -> CGImage {
    let filter = SCContentFilter(desktopIndependentWindow: window)
    let config = SCStreamConfiguration()
    let size = window.frame.size
    let nativeScale = max(1, CGFloat(filter.pointPixelScale))
    let scale = crop == nil ? min(nativeScale, 1280 / size.width, 720 / size.height) : nativeScale
    let width = max(1, Int((size.width * scale).rounded(.down)))
    let height = max(1, Int((size.height * scale).rounded(.down)))
    guard width <= 12_288, height <= 12_288, width * height <= 48_000_000 else {
        throw ComputerRefusal("invalid_request", "The source window exceeds the native capture limit")
    }
    if let crop, crop.width * scale > 5_120 || crop.height * scale > 5_120 {
        throw ComputerRefusal("invalid_request", "The crop exceeds the image limit")
    }
    config.width = width
    config.height = height
    config.showsCursor = false
    config.ignoreShadowsSingleWindow = true
    let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
    if let crop {
        // ScreenCaptureKit ignores sourceRect for single-window capture.
        let sx = CGFloat(image.width) / size.width
        let sy = CGFloat(image.height) / size.height
        let rectangle = CGRect(x: crop.minX * sx, y: crop.minY * sy,
                               width: crop.width * sx, height: crop.height * sy).integral
        guard let result = image.cropping(to: rectangle) else {
            throw ComputerRefusal("ui_unavailable", "The screenshot crop is unavailable")
        }
        return result
    }
    return image
}
