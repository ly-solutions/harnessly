import SwiftUI

struct NotchView: View {
    let snapshot: NotchSnapshot
    let metrics: NotchMetrics
    let expanded: Bool
    var visible = true
    var referenceDate: Date?
    var onHover: (Bool) -> Void = { _ in }

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var width: CGFloat { expanded ? metrics.cardWidth : metrics.compactWidth(for: snapshot.scene) }
    private var height: CGFloat { expanded ? metrics.cardHeight : metrics.topHeight }
    private var showWings: Bool { visible && !expanded && snapshot.scene != .idle }
    private var live: Bool { visible && referenceDate == nil && !reduceMotion }

    var body: some View {
        let mask = NotchMask(
            width: width,
            height: height,
            radius: expanded ? 26 : (metrics.floating ? metrics.topHeight / 2 : 12),
            ear: expanded || snapshot.scene != .idle ? 12 : 0,
            floating: metrics.floating
        )
        ZStack(alignment: .top) {
            Rectangle()
                .fill(.black)
                .clipShape(mask)
                .allowsHitTesting(false)
                .opacity(visible ? 1 : 0)

            ForEach(NotchScene.allCases.filter { $0 != .idle }, id: \.self) { scene in
                let shown = showWings && snapshot.scene == scene
                wings(for: scene, shown: shown)
                    .opacity(shown ? 1 : 0)
                    .blur(radius: shown || reduceMotion ? 0 : 4)
                    .scaleEffect(shown || reduceMotion ? 1 : 0.9)
                    .animation(referenceDate == nil ? NotchStyle.easeOut(0.20).delay(shown ? 0.14 : 0) : nil, value: shown)
                    .accessibilityHidden(!shown)
                    .allowsHitTesting(false)
            }

            Color.black.opacity(0.001)
                .frame(width: expanded ? metrics.cardWidth + 20 : width, height: expanded ? height + 22 : height + 2)
                .contentShape(Rectangle())
                .onHover(perform: onHover)
                .accessibilityHidden(true)

            card
                .padding(.top, metrics.topHeight)
                .opacity(expanded && visible ? 1 : 0)
                .animation(referenceDate == nil ? NotchStyle.easeOut(expanded ? 0.26 : 0.14).delay(expanded ? 0.16 : 0) : nil, value: expanded)
                .allowsHitTesting(expanded && visible)
                .accessibilityHidden(!expanded || !visible)
        }
        .frame(width: metrics.canvas.width, height: metrics.canvas.height, alignment: .top)
        .foregroundStyle(.white)
        .colorScheme(.dark)
    }

    private func wings(for scene: NotchScene, shown: Bool) -> some View {
        HStack(spacing: metrics.floating ? 8 : 0) {
            wingLeading(for: scene, shown: shown)
                .frame(maxWidth: metrics.floating ? nil : .infinity, alignment: .trailing)

            if let notchWidth = metrics.notchWidth {
                Spacer().frame(width: notchWidth + 28)
            }

            wingTrailing(for: scene, shown: shown)
                .frame(maxWidth: metrics.floating ? nil : .infinity, alignment: .leading)
        }
        .padding(.horizontal, metrics.floating ? 10 : 8)
        .frame(width: metrics.compactWidth(for: scene), height: metrics.topHeight)
    }

    @ViewBuilder
    private func wingLeading(for scene: NotchScene, shown: Bool) -> some View {
        switch scene {
        case .idle: EmptyView()
        case .working:
            NotchPip(color: NotchStyle.lime, active: live && shown)
        case .agents:
            HStack(spacing: 6) {
                NotchPip(color: NotchStyle.lime, active: live && shown)
                ForEach(0..<min(2, max(0, snapshot.agents.count - 1)), id: \.self) { _ in
                    NotchPip(color: .white.opacity(0.32))
                }
            }
        case .reply:
            NotchPip(color: NotchStyle.warning, active: live && shown)
        case .computer:
            let progress = snapshot.agents.first { $0.id == snapshot.computerUse.first?.id }?.progress
            NotchRing(progress: progress, rotating: shown && live)
        case .complete:
            NotchCheck(draw: shown, animate: live)
        }
    }

    @ViewBuilder
    private func wingTrailing(for scene: NotchScene, shown: Bool) -> some View {
        switch scene {
        case .idle: EmptyView()
        case .working:
            NotchElapsed(start: snapshot.agents.first?.startedAt, now: referenceDate, ticking: live && shown)
                .font(NotchStyle.mono(12.5))
                .foregroundStyle(NotchStyle.secondary)
        case .agents:
            Text(snapshot.agents.count, format: .number)
                .font(NotchStyle.mono(12.5))
                .foregroundStyle(NotchStyle.secondary)
        case .reply:
            Text("Нужен ответ")
                .font(NotchStyle.text(12.5, weight: .medium))
                .foregroundStyle(NotchStyle.warning)
        case .computer:
            Text(snapshot.computerUse.first?.application ?? "")
                .font(NotchStyle.text(12.5, weight: .medium))
                .lineLimit(1)
        case .complete:
            Text(snapshot.completion?.name ?? "")
                .font(NotchStyle.text(12.5, weight: .medium))
                .lineLimit(1)
        }
    }

    private var card: some View {
        VStack(spacing: 0) {
            HStack(alignment: .firstTextBaseline) {
                Text("Агенты").font(NotchStyle.text(12))
                Spacer()
                Text("\(snapshot.activeCount) в работе").font(NotchStyle.mono(12))
            }
            .foregroundStyle(NotchStyle.tertiary)
            .padding(.top, 14)
            .padding(.bottom, 4)

            ScrollView {
                VStack(spacing: 0) {
                    let rows = rows
                    ForEach(Array(rows.enumerated()), id: \.element.id) { index, row in
                        agentRow(row)
                            .opacity(expanded ? 1 : 0)
                            .offset(y: expanded || reduceMotion ? 0 : -6)
                            .animation(
                                referenceDate == nil
                                    ? NotchStyle.easeOut(expanded ? 0.32 : 0.14).delay(expanded ? 0.14 + Double(min(index, 6)) * 0.05 : 0)
                                    : nil,
                                value: expanded
                            )
                    }
                }
            }
            .scrollIndicators(.hidden)
        }
        .padding(.horizontal, 20)
        .padding(.bottom, 16)
        .frame(width: metrics.cardWidth, height: metrics.cardHeight - metrics.topHeight)
    }

    private struct AgentRow: Identifiable {
        let id: String
        let name: String
        let status: String
        let workspace: String
        let start: Date?
        let progress: Double?
        let color: Color
        var glowing = false
    }

    private var rows: [AgentRow] {
        let active = snapshot.agents.map { agent in
            let cursor = snapshot.computerUse.first { $0.id == agent.id }
            let color: Color = agent.needsReply ? NotchStyle.warning : (cursor.map { Color(nsColor: $0.color) } ?? NotchStyle.lime)
            return AgentRow(
                id: "\(agent.id.workspace)/\(agent.id.conversation)",
                name: agent.name,
                status: cursor?.application ?? agent.status,
                workspace: snapshot.spaceName(agent.id.workspace),
                start: agent.startedAt,
                progress: agent.progress,
                color: color,
                glowing: cursor == nil || agent.needsReply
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
                color: Color(nsColor: cursor.color)
            )
        } + snapshot.permissions.map { permission in
            AgentRow(
                id: "permission/\(permission.id)",
                name: permission.name,
                status: "Нужен ответ",
                workspace: snapshot.spaceName(permission.id),
                start: permission.startedAt,
                progress: nil,
                color: NotchStyle.warning,
                glowing: true
            )
        }
    }

    private func agentRow(_ row: AgentRow) -> some View {
        VStack(spacing: 0) {
            Rectangle().fill(NotchStyle.line).frame(height: 1)
            HStack(alignment: .top, spacing: 12) {
                NotchPip(color: row.color, active: row.glowing && live && expanded)
                    .padding(.top, 6)
                    .frame(width: 8)
                VStack(alignment: .leading, spacing: 3) {
                    Text(row.name).font(NotchStyle.text(14, weight: .medium)).lineLimit(1)
                    Text(row.status)
                        .font(NotchStyle.text(12.5))
                        .foregroundStyle(NotchStyle.secondary)
                        .lineLimit(1)
                    if let progress = row.progress, progress.isFinite {
                        GeometryReader { proxy in
                            Capsule()
                                .fill(NotchStyle.line)
                                .overlay(alignment: .leading) {
                                    Capsule()
                                        .fill(.white)
                                        .frame(width: proxy.size.width * min(1, max(0, progress)))
                                        .animation(live ? .linear(duration: 1) : nil, value: progress)
                                }
                        }
                        .frame(height: 2)
                        .padding(.top, 6)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                VStack(alignment: .trailing, spacing: 4) {
                    NotchElapsed(start: row.start, now: referenceDate, ticking: live && expanded)
                        .font(NotchStyle.mono(12))
                    Text(row.workspace).font(NotchStyle.text(12)).lineLimit(1)
                }
                .foregroundStyle(NotchStyle.tertiary)
                .frame(maxWidth: 140, alignment: .trailing)
                .fixedSize(horizontal: true, vertical: false)
            }
            .padding(.vertical, 11)
        }
        .accessibilityElement(children: .combine)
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
            .frame(width: 7, height: 7)
            .shadow(color: active ? color.opacity(0.5) : .clear, radius: 5)
            .opacity(active && dim ? 0.45 : 1)
            .onChange(of: active, initial: true) { _, active in
                withAnimation(active ? .easeInOut(duration: 1.2).repeatForever(autoreverses: true) : nil) {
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
            .strokeBorder(.white.opacity(0.16), lineWidth: 2)
            .overlay {
                Circle()
                    .trim(from: 0, to: fraction)
                    .stroke(.white, style: StrokeStyle(lineWidth: 2, lineCap: .round))
                    .padding(1)
                    .rotationEffect(.degrees(turn && progress == nil ? 270 : -90))
                    .animation(.linear(duration: 1), value: fraction)
            }
            .frame(width: 14, height: 14)
            .onChange(of: rotating && progress == nil, initial: true) { _, spins in
                withAnimation(spins ? .linear(duration: 1.6).repeatForever(autoreverses: false) : nil) {
                    turn = spins
                }
            }
            .accessibilityHidden(true)
    }
}

private struct NotchCheck: View {
    let draw: Bool
    let animate: Bool

    var body: some View {
        Path { path in
            path.move(to: CGPoint(x: 3.5, y: 8.5))
            path.addLine(to: CGPoint(x: 6.5, y: 11.5))
            path.addLine(to: CGPoint(x: 12.5, y: 4.5))
        }
        .trim(from: 0, to: draw ? 1 : 0)
        .stroke(NotchStyle.lime, style: StrokeStyle(lineWidth: 2, lineCap: .round, lineJoin: .round))
        .frame(width: 14, height: 14)
        .animation(animate ? NotchStyle.easeOut(0.42).delay(draw ? 0.28 : 0) : nil, value: draw)
        .accessibilityHidden(true)
    }
}
