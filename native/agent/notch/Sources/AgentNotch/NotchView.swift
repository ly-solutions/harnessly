import SwiftUI

struct NotchView: View {
    let snapshot: NotchSnapshot
    let metrics: NotchMetrics
    let expanded: Bool
    var peek: NotchPeek?
    var visible = true
    var referenceDate: Date?
    var toggle: () -> Void = {}
    var openChat: (DesktopChatTarget) -> Void = { _ in }
    var approveOnce: ((DesktopChatTarget) -> Void)? = nil

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var alert: NotchPeek? { expanded ? nil : peek }
    private var compactWidth: CGFloat { metrics.compactWidth(for: snapshot.scene) }
    private var width: CGFloat {
        if expanded { return metrics.cardWidth }
        return alert == nil ? compactWidth : metrics.peekWidth
    }
    private var height: CGFloat {
        if expanded { return metrics.cardHeight }
        return alert == nil ? metrics.topHeight : metrics.peekHeight
    }
    private var radius: CGFloat {
        if expanded { return 24 }
        if alert != nil { return 20 }
        return metrics.floating ? metrics.topHeight / 2 : 10
    }
    private var live: Bool { visible && referenceDate == nil && !reduceMotion }

    var body: some View {
        let mask = NotchMask(
            width: width, height: height, radius: radius,
            ear: expanded || alert != nil || snapshot.scene != .idle ? 7 : 0,
            floating: metrics.floating
        )
        ZStack(alignment: .top) {
            Rectangle()
                .fill(.black)
                .clipShape(mask)
                .allowsHitTesting(false)
                .opacity(visible ? 1 : 0)

            ForEach(NotchScene.allCases.filter { $0 != .idle }, id: \.self) { scene in
                let shown = visible && !expanded && alert == nil && snapshot.scene == scene
                wings(for: scene, shown: shown)
                    .opacity(shown ? 1 : 0)
                    .animation(live ? .easeOut(duration: shown ? 0.26 : 0.16).delay(shown ? 0.08 : 0) : nil, value: shown)
                    .scaleEffect(shown || reduceMotion ? 1 : 0.6)
                    .animation(live ? (shown ? NotchStyle.open.delay(0.04) : .easeOut(duration: 0.20)) : nil, value: shown)
                    .accessibilityHidden(!shown)
                    .allowsHitTesting(false)
            }

            Button(action: toggle) {
                Color.black.opacity(0.005)
                    .frame(width: width, height: expanded ? metrics.topHeight : height + 2)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(expanded ? "Свернуть агентов" : "Показать агентов")
            .allowsHitTesting(visible)

            if let alert {
                peekView(alert)
                    .padding(.top, metrics.topHeight)
                    .transition(.asymmetric(
                        insertion: .opacity.combined(with: .offset(y: reduceMotion ? 0 : -6))
                            .animation(live ? .easeInOut(duration: 0.26).delay(0.14) : nil),
                        removal: .opacity.animation(live ? .easeInOut(duration: 0.12) : nil)
                    ))
                    .allowsHitTesting(false)
            }

            card
                .padding(.top, metrics.topHeight)
                .opacity(expanded && visible ? 1 : 0)
                .animation(live ? .easeInOut(duration: expanded ? 0.22 : 0.12).delay(expanded ? 0.12 : 0) : nil, value: expanded)
                .allowsHitTesting(expanded && visible)
                .accessibilityHidden(!expanded || !visible)
        }
        .frame(width: metrics.canvas.width, height: metrics.canvas.height, alignment: .top)
        .foregroundStyle(.white)
        .colorScheme(.dark)
    }

    private func wings(for scene: NotchScene, shown: Bool) -> some View {
        let span = max(20, scene.wingWidth - 8)
        return HStack(spacing: 8) {
            wingLeading(for: scene, shown: shown).frame(width: span, alignment: .trailing)
            if let notchWidth = metrics.notchWidth { Spacer().frame(width: notchWidth) }
            wingTrailing(for: scene, shown: shown)
                .lineLimit(1)
                .minimumScaleFactor(0.72)
                .frame(width: span, alignment: .leading)
        }
        .frame(height: metrics.topHeight)
    }

    @ViewBuilder
    private func wingLeading(for scene: NotchScene, shown: Bool) -> some View {
        switch scene {
        case .idle: EmptyView()
        case .working:
            NotchBrandMark(hasArc: true, spinning: live && shown)
        case .agents:
            HStack(spacing: 3) {
                ForEach(0..<3) { index in
                    Circle()
                        .fill(index == 0 ? NotchStyle.lime : .white.opacity(0.35))
                        .frame(width: 5, height: 5)
                }
            }
        case .reply:
            questionMark
        case .computer:
            appIcon(snapshot.computerUse.first, size: 18)
        }
    }

    @ViewBuilder
    private func wingTrailing(for scene: NotchScene, shown: Bool) -> some View {
        switch scene {
        case .idle: EmptyView()
        case .working:
            NotchElapsed(start: snapshot.agents.first?.startedAt, now: referenceDate, ticking: live && shown)
                .font(NotchStyle.text(12.5, weight: .semibold).monospacedDigit())
        case .agents:
            Text(snapshot.workingCount, format: .number)
                .font(NotchStyle.text(12.5, weight: .semibold).monospacedDigit())
        case .reply:
            Text(snapshot.waitingCount, format: .number)
                .font(NotchStyle.text(12.5, weight: .semibold).monospacedDigit())
                .foregroundStyle(NotchStyle.orange)
                .accessibilityLabel("\(snapshot.waitingCount) ждёт")
        case .computer:
            if let progress = snapshot.computerProgress {
                Text(progress, format: .percent.precision(.fractionLength(0)))
                    .font(NotchStyle.text(12.5, weight: .semibold).monospacedDigit())
            }
        }
    }

    private var questionMark: some View {
        Text("?")
            .font(NotchStyle.text(11.5, weight: .bold))
            .foregroundStyle(.black)
            .frame(width: 18, height: 18)
            .background(NotchStyle.orange, in: Circle())
            .accessibilityHidden(true)
    }

    private func peekView(_ alert: NotchPeek) -> some View {
        HStack(spacing: 10) {
            if alert.kind == .completion {
                NotchCheck(animate: live)
                    .frame(width: 18, height: 18)
                    .background(NotchStyle.green, in: Circle())
            } else {
                questionMark
            }
            Text(alert.title)
                .font(NotchStyle.text(13, weight: .semibold))
                .lineLimit(1)
            Spacer(minLength: 0)
            Text(alert.subtitle)
                .font(NotchStyle.text(12).monospacedDigit())
                .foregroundStyle(NotchStyle.tertiary)
                .lineLimit(1)
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 4)
        .frame(width: metrics.peekWidth, height: 46)
        .accessibilityElement(children: .combine)
    }

    private var card: some View {
        let rows = rows
        return VStack(spacing: 0) {
            HStack {
                Text("Агенты").font(NotchStyle.text(12))
                Spacer()
                Text("\(snapshot.workingCount) в работе · \(snapshot.waitingCount) ждёт")
                    .font(NotchStyle.text(12).monospacedDigit())
            }
            .foregroundStyle(NotchStyle.tertiary)
            .padding(.horizontal, 10)
            .frame(height: 26)

            if rows.count > 3 {
                ScrollView { agentList(rows) }
                    .scrollIndicators(.hidden)
            } else {
                agentList(rows)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, 4)
        .padding(.bottom, 10)
        .frame(width: metrics.cardWidth, height: metrics.cardHeight - metrics.topHeight, alignment: .top)
    }

    private func agentList(_ rows: [AgentRow]) -> some View {
        VStack(spacing: 0) {
            ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                NotchRowBackground {
                    agentRow(row)
                }
                .opacity(expanded ? 1 : 0)
                .offset(y: expanded || reduceMotion ? 0 : -6)
                .animation(
                    live ? .easeOut(duration: expanded ? 0.26 : 0.10)
                        .delay(expanded ? 0.05 + Double(min(index, 6)) * 0.04 : 0) : nil,
                    value: expanded
                )
            }
        }
    }

    private struct AgentRow: Identifiable {
        let id: String
        let name: String
        let status: String
        let workspace: String
        let start: Date?
        let progress: Double?
        let wantsReply: Bool
        var cursor: NotchComputerUse? = nil
        var target: DesktopChatTarget? = nil
    }

    private var rows: [AgentRow] {
        let active = snapshot.agents.map { agent in
            AgentRow(
                id: "\(agent.id.workspace)/\(agent.id.conversation)",
                name: agent.name,
                status: agent.status,
                workspace: snapshot.spaceName(agent.id.workspace),
                start: agent.startedAt,
                progress: agent.progress,
                wantsReply: agent.needsReply,
                cursor: snapshot.computerUse.first { $0.id == agent.id },
                target: agent.target
            )
        }
        let cursors = snapshot.computerUse.filter { cursor in !snapshot.agents.contains { $0.id == cursor.id } }
        return active + cursors.map { cursor in
            AgentRow(
                id: "\(cursor.id.workspace)/\(cursor.id.conversation)",
                name: cursor.label,
                status: cursor.application,
                workspace: snapshot.spaceName(cursor.id.workspace),
                start: nil,
                progress: nil,
                wantsReply: false,
                cursor: cursor
            )
        } + snapshot.permissions.map { permission in
            AgentRow(
                id: "permission/\(permission.id)",
                name: permission.name,
                status: "Нужен ответ",
                workspace: snapshot.spaceName(permission.id),
                start: permission.startedAt,
                progress: nil,
                wantsReply: true
            )
        }
    }

    private func titleAndSubtitle(_ title: String, _ subtitle: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(1)
            Text(subtitle).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(1)
        }
    }

    private func agentRow(_ row: AgentRow) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            if let target = row.target, target.url != nil {
                Button { openChat(target) } label: { rowHeader(row) }
                    .buttonStyle(.plain)
            } else {
                rowHeader(row)
            }

            if row.wantsReply, let target = row.target, target.url != nil {
                HStack(spacing: 6) {
                    if let approveOnce {
                        Button { approveOnce(target) } label: {
                            actionLabel("Разрешить один раз", color: .white, textColor: .black)
                        }
                        .buttonStyle(.plain)
                    }
                    Button { openChat(target) } label: {
                        actionLabel("Открыть чат", color: NotchStyle.fill, textColor: .white)
                    }
                    .buttonStyle(.plain)
                }
                .padding(.leading, 30)
            }
        }
        .padding(10)
        .frame(minHeight: row.wantsReply && row.target?.url != nil ? 86 : 62, alignment: .topLeading)
    }

    private func actionLabel(_ title: String, color: Color, textColor: Color) -> some View {
        Text(title)
            .font(NotchStyle.text(12, weight: .medium))
            .foregroundStyle(textColor)
            .padding(.horizontal, 10)
            .frame(height: 24)
            .background(color, in: .rect(cornerRadius: 7))
    }

    private func rowHeader(_ row: AgentRow) -> some View {
        HStack(alignment: .top, spacing: 12) {
            if let cursor = row.cursor {
                appIcon(cursor, size: 18)
            } else if row.wantsReply {
                questionMark
            } else {
                NotchBrandMark()
            }
            VStack(alignment: .leading, spacing: 0) {
                titleAndSubtitle(row.name, row.status)
                if let progress = row.progress, progress.isFinite {
                    GeometryReader { proxy in
                        Capsule()
                            .fill(NotchStyle.fill)
                            .overlay(alignment: .leading) {
                                Capsule().fill(.white).frame(width: proxy.size.width * min(1, max(0, progress)))
                                    .animation(live ? .linear(duration: 1) : nil, value: progress)
                            }
                    }
                    .frame(height: 2)
                    .padding(.top, 8)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            VStack(alignment: .trailing, spacing: 6) {
                NotchElapsed(start: row.start, now: referenceDate, ticking: live && expanded)
                    .font(NotchStyle.text(12).monospacedDigit())
                    .foregroundStyle(row.wantsReply ? NotchStyle.orange : NotchStyle.tertiary)
                Text(row.workspace)
                    .font(NotchStyle.text(12))
                    .foregroundStyle(NotchStyle.tertiary)
                    .lineLimit(1)
            }
            .frame(maxWidth: 100, alignment: .trailing)
            .fixedSize(horizontal: true, vertical: false)
        }
        .contentShape(Rectangle())
    }

    @ViewBuilder
    private func appIcon(_ cursor: NotchComputerUse?, size: CGFloat) -> some View {
        if let icon = cursor?.icon {
            Image(nsImage: icon)
                .resizable()
                .scaledToFit()
                .frame(width: size, height: size)
                .accessibilityHidden(true)
        } else {
            let isNumbers = cursor?.application == "Numbers"
            Image(systemName: isNumbers ? "chart.bar.fill" : "app")
                .font(.system(size: size * 0.55, weight: .semibold))
                .frame(width: size, height: size)
                .background(
                    isNumbers ? NotchStyle.green : NotchStyle.fill,
                    in: .rect(cornerRadius: size * 0.25)
                )
            .accessibilityHidden(true)
        }
    }
}

private struct NotchElapsed: View {
    let start: Date?
    let now: Date?
    let ticking: Bool

    var body: some View {
        if let start {
            if ticking {
                TimelineView(.periodic(from: start, by: 1)) { context in
                    Text(time(start: start, end: context.date))
                }
            } else {
                Text(time(start: start, end: now ?? .now))
            }
        }
    }

    private func time(start: Date, end: Date) -> String {
        let elapsed = max(0, Int(end.timeIntervalSince(start)))
        return String(format: "%d:%02d", elapsed / 60, elapsed % 60)
    }
}

private struct NotchRowBackground<Content: View>: View {
    @ViewBuilder let content: () -> Content
    @State private var hovering = false

    var body: some View {
        content()
            .background(hovering ? NotchStyle.fill : .clear, in: .rect(cornerRadius: 12))
            .onHover { hovering = $0 }
    }
}

private struct NotchBrandMark: View {
    var hasArc = false
    var spinning = false
    @State private var turned = false

    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 5).fill(Color(white: 0.12))
            Canvas { context, canvas in
                let scale = canvas.width / 1024
                func point(_ x: CGFloat, _ y: CGFloat) -> CGPoint {
                    CGPoint(x: (235.1 + x) * scale, y: (712.2 + y) * scale)
                }
                let mark = Path { p in
                    p.addRect(CGRect(origin: point(29.12, -400.4), size: CGSize(width: 106.6 * scale, height: 400.4 * scale)))
                    p.move(to: point(244.4, -305.76))
                    p.addQuadCurve(to: point(363.48, -240.24), control: point(330, -305.76))
                    p.addQuadCurve(to: point(379.6, -158.8), control: point(379.6, -209.04))
                    p.addLine(to: point(379.6, 0))
                    p.addLine(to: point(273, 0))
                    p.addLine(to: point(273, -150.8))
                    p.addQuadCurve(to: point(227.24, -219.44), control: point(273, -219.44))
                    p.addQuadCurve(to: point(169.26, -186.42), control: point(188, -219.44))
                    p.addLine(to: point(127.34, -252.88))
                    p.addQuadCurve(to: point(244.4, -305.76), control: point(173.43, -305.76))
                    p.closeSubpath()
                }
                context.fill(mark, with: .color(Color(white: 0.95)))
                context.fill(Path(ellipseIn: CGRect(x: 661.6 * scale, y: 614 * scale, width: 108 * scale, height: 108 * scale)),
                             with: .color(NotchStyle.lime))
            }
            if hasArc {
                Circle()
                    .trim(from: 0, to: 0.25)
                    .stroke(NotchStyle.lime, style: StrokeStyle(lineWidth: 1.6, lineCap: .round))
                    .frame(width: 21, height: 21)
                    .rotationEffect(.degrees(turned ? 270 : -90))
            }
        }
        .frame(width: 18, height: 18)
        .onChange(of: spinning, initial: true) { _, spinning in
            withAnimation(spinning ? .linear(duration: 1.6).repeatForever(autoreverses: false) : nil) {
                turned = spinning
            }
        }
        .accessibilityHidden(true)
    }
}

private struct NotchCheck: View {
    let animate: Bool

    @State private var drawn = false

    var body: some View {
        Path { path in
            path.move(to: CGPoint(x: 5.2, y: 9.3))
            path.addLine(to: CGPoint(x: 7.8, y: 11.9))
            path.addLine(to: CGPoint(x: 12.8, y: 6.6))
        }
        .trim(from: 0, to: drawn || !animate ? 1 : 0)
        .stroke(.black, style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
        .frame(width: 18, height: 18)
        .onAppear {
            withAnimation(animate ? .easeOut(duration: 0.36).delay(0.32) : nil) { drawn = true }
        }
    }
}
