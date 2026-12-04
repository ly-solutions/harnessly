import CoreText
import SwiftUI

enum NotchStyle {
    static let lime = Color(red: 212 / 255, green: 1, blue: 58 / 255)
    static let warning = Color(red: 245 / 255, green: 181 / 255, blue: 68 / 255)
    static let secondary = Color.white.opacity(0.64)
    static let tertiary = Color.white.opacity(0.44)
    static let line = Color.white.opacity(0.08)
    static let open = Animation.spring(response: 0.52, dampingFraction: 0.66)
    static let fold = Animation.spring(response: 0.42, dampingFraction: 1)

    static func easeOut(_ duration: Double) -> Animation {
        .timingCurve(0.16, 1, 0.3, 1, duration: duration)
    }

    static func text(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        _ = registerFonts
        return .custom("Inter-Regular", fixedSize: size).weight(weight)
    }

    static func mono(_ size: CGFloat) -> Font {
        _ = registerFonts
        return .custom("JetBrainsMono-Regular", fixedSize: size).weight(.medium).monospacedDigit()
    }

    static let registerFonts: Bool = {
        #if SWIFT_PACKAGE
        let resources = Bundle.module.resourceURL
        #else
        let resources = Bundle.main.resourceURL?.appendingPathComponent("AgentNotch")
        #endif
        guard let resources else { return false }
        let registered = ["Inter.ttf", "JetBrainsMono.ttf"].map {
            CTFontManagerRegisterFontsForURL(resources.appendingPathComponent($0) as CFURL, .process, nil)
        }
        return registered.allSatisfy { $0 }
    }()
}

struct NotchMetrics: Equatable {
    let notchWidth: CGFloat?
    let topHeight: CGFloat
    let availableWidth: CGFloat

    init(notchWidth: CGFloat?, topHeight: CGFloat, availableWidth: CGFloat = 600) {
        self.notchWidth = notchWidth
        self.topHeight = topHeight
        self.availableWidth = availableWidth
    }

    var floating: Bool { notchWidth == nil }
    var cardWidth: CGFloat { min(520, availableWidth - 24) }
    var cardHeight: CGFloat { topHeight + 236 }
    var canvas: CGSize {
        CGSize(width: min(availableWidth, max(600, (notchWidth ?? 0) + 324)), height: cardHeight + 32)
    }

    func compactWidth(for scene: NotchScene) -> CGFloat {
        if let notchWidth {
            return min(availableWidth - 24, notchWidth + scene.wingWidth * 2)
        }
        return scene == .idle ? 72 : max(88, scene.wingWidth + 34)
    }
}

// One shape inside a fixed canvas. Width, height and both corner radii animate together.
struct NotchMask: Shape {
    var width: CGFloat
    var height: CGFloat
    var radius: CGFloat
    var ear: CGFloat
    let floating: Bool

    var animatableData: AnimatablePair<AnimatablePair<CGFloat, CGFloat>, AnimatablePair<CGFloat, CGFloat>> {
        get { .init(.init(width, height), .init(radius, ear)) }
        set {
            (width, height) = (newValue.first.first, newValue.first.second)
            (radius, ear) = (newValue.second.first, newValue.second.second)
        }
    }

    func path(in canvas: CGRect) -> Path {
        let edge = (canvas.width - width) / 2
        let right = canvas.width - edge
        let ear = max(ear, 0)
        let radius = min(max(radius, 0), height / 2)
        if floating {
            return Path(roundedRect: CGRect(x: edge, y: 0, width: width, height: height), cornerRadius: radius)
        }
        return Path { path in
            path.move(to: CGPoint(x: edge - ear, y: 0))
            path.addQuadCurve(to: CGPoint(x: edge, y: ear), control: CGPoint(x: edge, y: 0))
            path.addLine(to: CGPoint(x: edge, y: height - radius))
            path.addQuadCurve(to: CGPoint(x: edge + radius, y: height), control: CGPoint(x: edge, y: height))
            path.addLine(to: CGPoint(x: right - radius, y: height))
            path.addQuadCurve(to: CGPoint(x: right, y: height - radius), control: CGPoint(x: right, y: height))
            path.addLine(to: CGPoint(x: right, y: ear))
            path.addQuadCurve(to: CGPoint(x: right + ear, y: 0), control: CGPoint(x: right, y: 0))
            path.closeSubpath()
        }
    }
}
