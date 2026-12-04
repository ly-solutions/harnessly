import AppKit

let directory = URL(fileURLWithPath: CommandLine.arguments[1], isDirectory: true)
let width = 640
let height = 400

for scale in 1...2 {
    let bitmap = NSBitmapImageRep(bitmapDataPlanes: nil, pixelsWide: width * scale, pixelsHigh: height * scale,
        bitsPerSample: 8, samplesPerPixel: 4, hasAlpha: true, isPlanar: false, colorSpaceName: .deviceRGB,
        bytesPerRow: 0, bitsPerPixel: 0)!
    let context = NSGraphicsContext(bitmapImageRep: bitmap)!
    NSGraphicsContext.saveGraphicsState()
    NSGraphicsContext.current = context
    let cg = context.cgContext
    cg.scaleBy(x: CGFloat(scale), y: CGFloat(scale))

    let background = NSColor(srgbRed: 0.091, green: 0.098, blue: 0.126, alpha: 1)
    cg.setFillColor(background.cgColor)
    cg.fill(CGRect(x: 0, y: 0, width: width, height: height))

    let arrowColor = NSColor(srgbRed: 0.67, green: 0.70, blue: 0.76, alpha: 0.78)
    cg.setStrokeColor(arrowColor.cgColor)
    cg.setLineWidth(1.5)
    cg.setLineCap(.round)
    cg.setLineJoin(.round)
    cg.move(to: CGPoint(x: 269, y: 208))
    cg.addLine(to: CGPoint(x: 368, y: 208))
    cg.move(to: CGPoint(x: 359, y: 217))
    cg.addLine(to: CGPoint(x: 368, y: 208))
    cg.addLine(to: CGPoint(x: 359, y: 199))
    cg.strokePath()

    // Finder draws icon names with the system appearance. This neutral
    // background keeps both the light and dark appearance's text legible.
    let labelBackground = NSColor(srgbRed: 0.46, green: 0.47, blue: 0.49, alpha: 1)
    labelBackground.setFill()
    for x in [158, 482] {
        let label = CGRect(x: x - 56, y: 112, width: 112, height: 24)
        NSBezierPath(roundedRect: label, xRadius: 8, yRadius: 8).fill()
    }

    let title = NSAttributedString(string: "Перетащи Harnessly в Программы", attributes: [
        .font: NSFont.systemFont(ofSize: 17, weight: .medium),
        .foregroundColor: NSColor(srgbRed: 0.89, green: 0.91, blue: 0.95, alpha: 1),
    ])
    title.draw(at: CGPoint(x: (CGFloat(width) - title.size().width) / 2, y: 68))

    NSGraphicsContext.restoreGraphicsState()
    let filename = scale == 1 ? "background.png" : "background@2x.png"
    try bitmap.representation(using: .png, properties: [:])!.write(to: directory.appendingPathComponent(filename))
}
