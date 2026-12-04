import SwiftUI

struct NotchView: View {
    let snapshot: NotchSnapshot
    let metrics: NotchMetrics
    let expanded: Bool
    var peek: NotchPeek?
    var visible = true
    var referenceDate: Date?
    var onHover: (Bool) -> Void = { _ in }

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
        if expanded { return 32 }
        if alert != nil { return 26 }
        return metrics.floating ? metrics.topHeight / 2 : 10
    }
    private var live: Bool { visible && referenceDate == nil && !reduceMotion }

    var body: some View {
        let mask = NotchMask(
            width: width, height: height, radius: radius,
            ear: expanded || alert != nil || snapshot.scene != .idle ? 10 : 0,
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
                    .blur(radius: shown || reduceMotion ? 0 : 3)
                    .animation(live ? .easeInOut(duration: shown ? 0.26 : 0.14).delay(shown ? 0.12 : 0) : nil, value: shown)
                    .scaleEffect(shown || reduceMotion ? 1 : 0.85)
                    .animation(live ? (shown ? NotchStyle.open.delay(0.08) : .easeInOut(duration: 0.30)) : nil, value: shown)
                    .accessibilityHidden(!shown)
                    .allowsHitTesting(false)
            }

            Color.black.opacity(0.005)
                .frame(width: expanded ? metrics.cardWidth + 20 : compactWidth + 8,
                       height: expanded ? height + 12 : metrics.topHeight + 4)
                .overlay {
                    if referenceDate == nil { NotchHoverArea(onHover: onHover) }
                }
                .accessibilityHidden(true)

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
        HStack(spacing: 0) {
            wingLeading(for: scene, shown: shown).frame(width: 52)
            if let notchWidth = metrics.notchWidth { Spacer().frame(width: notchWidth + 8) }
            wingTrailing(for: scene, shown: shown).frame(width: 52)
        }
        .frame(height: metrics.topHeight)
    }

    @ViewBuilder
    private func wingLeading(for scene: NotchScene, shown: Bool) -> some View {
        switch scene {
        case .idle: EmptyView()
        case .working:
            NotchPip(color: NotchStyle.lime, active: live && shown)
        case .agents:
            HStack(spacing: -3) {
                NotchPip(color: NotchStyle.lime, active: live && shown)
                ForEach(0..<min(2, max(0, snapshot.agents.count - 1)), id: \.self) { index in
                    NotchPip(color: .white.opacity(index == 0 ? 0.7 : 0.4))
                        .background(Circle().fill(.black).padding(-2))
                }
            }
        case .reply:
            NotchPip(color: NotchStyle.orange, active: live && shown)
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
                .font(.system(size: 13, weight: .semibold).monospacedDigit())
        case .agents:
            Text(snapshot.agents.count, format: .number)
                .font(.system(size: 13, weight: .semibold).monospacedDigit())
        case .reply:
            Text("!")
                .font(.system(size: 11, weight: .bold))
                .foregroundStyle(.black)
                .frame(width: 16, height: 16)
                .background(NotchStyle.orange, in: Circle())
                .accessibilityLabel("Нужен ответ")
        case .computer:
            let progress = snapshot.agents.first { $0.id == snapshot.computerUse.first?.id }?.progress
            NotchRing(progress: progress, rotating: shown && live)
                .accessibilityLabel("Computer use")
        }
    }

    private func peekView(_ alert: NotchPeek) -> some View {
        HStack(spacing: 12) {
            ZStack {
                Circle().fill(alert.kind == .completion ? NotchStyle.green : NotchStyle.orange)
                if alert.kind == .completion {
                    NotchCheck(animate: live)
                } else {
                    Text("?").font(.system(size: 15, weight: .bold)).foregroundStyle(.black)
                }
            }
            .frame(width: 30, height: 30)
            .accessibilityHidden(true)
            titleAndSubtitle(alert.title, alert.subtitle)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 18)
        .padding(.top, 2)
        .frame(width: metrics.peekWidth, height: 52)
        .accessibilityElement(children: .combine)
    }

    private var card: some View {
        let rows = rows
        return Group {
            if rows.count > 3 {
                ScrollView { agentList(rows) }
                    .scrollIndicators(.hidden)
            } else {
                agentList(rows)
            }
        }
        .frame(width: metrics.cardWidth, height: metrics.cardHeight - metrics.topHeight, alignment: .top)
    }

    private func agentList(_ rows: [AgentRow]) -> some View {
        VStack(spacing: 14) {
            ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                agentRow(row)
                    .opacity(expanded ? 1 : 0)
                    .offset(y: expanded || reduceMotion ? 0 : -8)
                    .scaleEffect(expanded || reduceMotion ? 1 : 0.98)
                    .animation(
                        live ? .easeInOut(duration: expanded ? 0.30 : 0.10)
                            .delay(expanded ? 0.06 + Double(min(index, 6)) * 0.04 : 0) : nil,
                        value: expanded
                    )
            }
        }
        .padding(.horizontal, 20)
        .padding(.top, 6)
        .padding(.bottom, 18)
        .frame(maxWidth: .infinity, alignment: .top)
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
                cursor: snapshot.computerUse.first { $0.id == agent.id }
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
            Text(title).font(.system(size: 14, weight: .semibold)).lineLimit(1)
            Text(subtitle).font(.system(size: 12)).foregroundStyle(NotchStyle.secondary).lineLimit(1)
        }
    }

    private func agentRow(_ row: AgentRow) -> some View {
        HStack(spacing: 12) {
            if let cursor = row.cursor {
                appIcon(cursor, size: 32)
                    .overlay(alignment: .bottomTrailing) {
                        Circle().fill(Color(nsColor: cursor.color)).frame(width: 6, height: 6)
                    }
            } else {
                Text(String(row.workspace.first ?? "h"))
                    .font(.system(size: 14, weight: .semibold))
                    .frame(width: 32, height: 32)
                    .background(row.wantsReply ? NotchStyle.blue : Color(white: 0.11), in: .rect(cornerRadius: 8))
                    .accessibilityHidden(true)
            }
            VStack(alignment: .leading, spacing: 0) {
                titleAndSubtitle(row.name, [row.workspace, row.status].filter { !$0.isEmpty }.joined(separator: " · "))
                if let progress = row.progress, progress.isFinite {
                    GeometryReader { proxy in
                        Capsule()
                            .fill(NotchStyle.fill)
                            .overlay(alignment: .leading) {
                                Capsule().fill(.white).frame(width: proxy.size.width * min(1, max(0, progress)))
                                    .animation(live ? .linear(duration: 1) : nil, value: progress)
                            }
                    }
                    .frame(height: 4)
                    .padding(.top, 7)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            NotchElapsed(start: row.start, now: referenceDate, ticking: live && expanded)
                .font(.system(size: 12).monospacedDigit())
                .foregroundStyle(row.wantsReply ? NotchStyle.orange : NotchStyle.secondary)
                .frame(maxHeight: .infinity, alignment: .top)
                .padding(.top, 1)
        }
        .frame(height: 46)
        .accessibilityElement(children: .combine)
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

private struct NotchPip: View {
    let color: Color
    var active = false

    @State private var dim = false

    var body: some View {
        Circle()
            .fill(color)
            .frame(width: 8, height: 8)
            .opacity(active && dim ? 0.4 : 1)
            .onChange(of: active, initial: true) { _, active in
                withAnimation(active ? .easeInOut(duration: 1).repeatForever(autoreverses: true) : nil) {
                    dim = active
                }
            }
            .accessibilityHidden(true)
    }
}

private struct NotchRing: View {
    let progress: Double?
    let rotating: Bool

    @State private var turn = false

    var body: some View {
        let fraction = progress.map { $0.isFinite ? min(1, max(0, $0)) : 0.35 } ?? 0.35
        Circle()
            .strokeBorder(.white.opacity(0.20), lineWidth: 2.4)
            .overlay {
                Circle()
                    .trim(from: 0, to: fraction)
                    .stroke(.white, style: StrokeStyle(lineWidth: 2.4, lineCap: .round))
                    .padding(1.2)
                    .rotationEffect(.degrees(turn && progress == nil ? 270 : -90))
                    .animation(.linear(duration: 1), value: fraction)
            }
            .frame(width: 16, height: 16)
            .onChange(of: rotating && progress == nil, initial: true) { _, spins in
                withAnimation(spins ? .linear(duration: 1.6).repeatForever(autoreverses: false) : nil) {
                    turn = spins
                }
            }
    }
}

private struct NotchCheck: View {
    let animate: Bool

    @State private var drawn = false

    var body: some View {
        Path { path in
            path.move(to: CGPoint(x: 3.8, y: 8.4))
            path.addLine(to: CGPoint(x: 6.5, y: 11.1))
            path.addLine(to: CGPoint(x: 12.2, y: 5.1))
        }
        .trim(from: 0, to: drawn || !animate ? 1 : 0)
        .stroke(.black, style: StrokeStyle(lineWidth: 2.6, lineCap: .round, lineJoin: .round))
        .frame(width: 16, height: 16)
        .onAppear {
            withAnimation(animate ? .easeInOut(duration: 0.38).delay(0.38) : nil) { drawn = true }
        }
    }
}
