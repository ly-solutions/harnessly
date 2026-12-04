import SwiftUI

enum NotchStyle {
    static let lime = Color(red: 212 / 255, green: 1, blue: 58 / 255)
    static let green = Color(red: 48 / 255, green: 209 / 255, blue: 88 / 255)
    static let orange = Color(red: 1, green: 159 / 255, blue: 10 / 255)
    static let blue = Color(red: 10 / 255, green: 132 / 255, blue: 1)
    static let secondary = Color(red: 235 / 255, green: 235 / 255, blue: 245 / 255).opacity(0.6)
    static let fill = Color(red: 120 / 255, green: 120 / 255, blue: 128 / 255).opacity(0.36)
    static let open = Animation.spring(response: 0.5, dampingFraction: 0.8)
    static let fold = Animation.spring(response: 0.36, dampingFraction: 1)
}

struct NotchMetrics: Equatable {
    let notchWidth: CGFloat?
    let topHeight: CGFloat
    var availableWidth: CGFloat = 600

    var floating: Bool { notchWidth == nil }
    var cardWidth: CGFloat { min(440, availableWidth - 24) }
    var peekWidth: CGFloat { min(364, availableWidth - 24) }
    var peekHeight: CGFloat { topHeight + 56 }
    var cardHeight: CGFloat { topHeight + 190 }
    var canvas: CGSize {
        CGSize(width: min(availableWidth, max(520, (notchWidth ?? 0) + 136)), height: max(300, cardHeight + 24))
    }

    func compactWidth(for scene: NotchScene) -> CGFloat {
        if let notchWidth {
            return scene == .idle ? notchWidth : min(availableWidth - 20, notchWidth + 112)
        }
        return scene == .idle ? 72 : 112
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
