import AppKit
import CoreText
import SwiftUI

enum NotchStyle {
    static let lime = Color(red: 212 / 255, green: 1, blue: 58 / 255)
    static let green = Color(red: 48 / 255, green: 209 / 255, blue: 88 / 255)
    static let orange = Color(red: 1, green: 159 / 255, blue: 10 / 255)
    static let secondary = Color.white.opacity(0.64)
    static let tertiary = Color.white.opacity(0.44)
    static let fill = Color.white.opacity(0.08)
    static let activeFill = Color.white.opacity(0.12)
    static let open = Animation.interpolatingSpring(stiffness: 250, damping: 21)
    static let fold = Animation.interpolatingSpring(stiffness: 250, damping: 25)
    static let width = Animation.interpolatingSpring(stiffness: 150, damping: 20)

    static func text(_ size: CGFloat, weight: Font.Weight = .regular) -> Font {
        if interRegistered {
            return .custom("Inter-Regular", fixedSize: size).weight(weight)
        }
        return .system(size: size, weight: weight)
    }

    static let interRegistered: Bool = {
        #if SWIFT_PACKAGE
        let resources = Bundle.module.resourceURL
        #else
        let resources = Bundle.main.resourceURL?.appendingPathComponent("AgentNotch")
        #endif
        guard let url = resources?.appendingPathComponent("Inter.ttf") else { return false }
        let registered = CTFontManagerRegisterFontsForURL(url as CFURL, .process, nil)
        return registered || NSFont(name: "Inter-Regular", size: 12) != nil
    }()
}

struct NotchMetrics: Equatable {
    let notchWidth: CGFloat?
    let topHeight: CGFloat
    var availableWidth: CGFloat = 600

    var floating: Bool { notchWidth == nil }
    var cardWidth: CGFloat { min(400, availableWidth - 24) }
    var peekWidth: CGFloat { min(340, availableWidth - 24) }
    var peekHeight: CGFloat { topHeight + 46 }
    var cardHeight: CGFloat { topHeight + 250 }
    var canvas: CGSize {
        CGSize(width: min(availableWidth, max(460, (notchWidth ?? 0) + 108)), height: max(400, cardHeight + 24))
    }

    func compactWidth(for scene: NotchScene) -> CGFloat {
        if let notchWidth {
            return min(availableWidth - 20, notchWidth + scene.wingWidth * 2)
        }
        return scene == .idle ? 72 : max(76, scene.wingWidth * 2)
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
