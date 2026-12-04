import AppKit
import SwiftUI

struct NotchView: View {
    let snapshot: NotchSnapshot
    let metrics: NotchMetrics
    var surface: NotchSurface?
    var left: NotchWidget?
    var right: NotchWidget?
    var peek: NotchPeek?
    var visible = true
    var referenceDate: Date?
    var hoverZone: (NotchZone) -> Void = { _ in }
    var hoverIsland: (Bool) -> Void = { _ in }
    var pin: (NotchZone) -> Void = { _ in }
    var select: (NotchAgent) -> Void = { _ in }
    var back: () -> Void = {}
    var openChat: (DesktopChatTarget) -> Void = { _ in }
    var stopComputerUse: () -> Void = {}
    var openMeeting: (URL) -> Void = { _ in }

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var alert: NotchPeek? { surface == nil ? peek : nil }
    private var width: CGFloat {
        if let surface { return metrics.width(for: surface) }
        return alert == nil ? metrics.compactWidth(left: left, right: right) : metrics.peekWidth
    }
    private var height: CGFloat {
        if let surface { return metrics.height(for: surface) }
        return alert == nil ? metrics.topHeight : metrics.peekHeight
    }
    private var live: Bool { visible && referenceDate == nil && !reduceMotion }

    var body: some View {
        let compact = surface == nil && alert == nil
        let wing = metrics.wingWidth(left: left, right: right)
        let mask = NotchMask(
            width: width, height: height,
            radius: surface != nil ? 22 : (alert != nil ? 18 : (metrics.floating ? metrics.topHeight / 2 : 10)),
            ear: !compact || wing > 0 ? 7 : 0, floating: metrics.floating
        )
        ZStack(alignment: .top) {
            Rectangle().fill(.black).clipShape(mask).allowsHitTesting(false)
            if referenceDate == nil {
                NotchTrackingArea(onHover: hoverIsland)
                    .frame(width: width, height: height + 2)
                    .accessibilityHidden(true)
                zones(wing: wing)
            }
            HStack(spacing: 0) {
                compactWing(left).frame(width: wing, alignment: .trailing)
                Spacer().frame(width: metrics.centerWidth)
                compactWing(right).frame(width: wing, alignment: .leading)
            }
            .frame(height: metrics.topHeight)
            .opacity(compact ? 1 : 0)
            .scaleEffect(compact || reduceMotion ? 1 : 0.7)
            .blur(radius: compact || reduceMotion ? 0 : 4)
            .animation(live ? .easeOut(duration: compact ? 0.24 : 0.15).delay(compact ? 0.08 : 0) : nil, value: compact)
            .allowsHitTesting(false)
            .accessibilityHidden(!compact)

            if let alert {
                peekView(alert)
                    .padding(.top, metrics.topHeight)
                    .transition(detailTransition)
                    .allowsHitTesting(false)
            }
            if let surface {
                detail(surface)
                    .frame(width: metrics.width(for: surface), height: surface.height, alignment: .top)
                    .padding(.top, metrics.topHeight)
                    .id(surface)
                    .transition(detailTransition)
            }
        }
        .frame(width: metrics.canvas.width, height: metrics.canvas.height, alignment: .top)
        .foregroundStyle(.white)
        .colorScheme(.dark)
        .opacity(visible ? 1 : 0)
    }

    private var detailTransition: AnyTransition {
        .asymmetric(insertion: .opacity.combined(with: .offset(y: reduceMotion ? 0 : -6))
            .animation(live ? .easeOut(duration: 0.22).delay(0.09) : nil),
                    removal: .opacity.animation(live ? .easeOut(duration: 0.11) : nil))
    }

    private func zones(wing: CGFloat) -> some View {
        HStack(spacing: 0) {
            if left != nil { zone(.left, width: wing, label: "Активность агентов") }
            else { Color.clear.frame(width: wing) }
            zone(.center, width: metrics.centerWidth, label: "Список агентов")
            if right != nil { zone(.right, width: wing, label: "События") }
            else { Color.clear.frame(width: wing) }
        }
        .frame(height: metrics.topHeight + 2)
    }

    private func zone(_ zone: NotchZone, width: CGFloat, label: String) -> some View {
        Button {
            pin(zone)
        } label: {
            Color.black.opacity(0.005)
                .frame(width: width, height: metrics.topHeight + 2)
                .contentShape(Rectangle())
                .background {
                    NotchTrackingArea { inside in
                        if inside { hoverZone(zone) }
                    }
                }
        }
        .buttonStyle(.plain)
        .accessibilityLabel(label)
    }

    @ViewBuilder
    private func compactWing(_ widget: NotchWidget?) -> some View {
        if let widget {
            HStack(spacing: 6) {
                switch widget {
                case .agents:
                    HStack(spacing: -4) {
                        ForEach(Array(snapshot.agents.prefix(2))) { agent in
                            ModelMark(provider: agent.provider)
                        }
                    }
                    Text(snapshot.workingCount, format: .number)
                    Text("в работе").foregroundStyle(NotchStyle.secondary)
                case .question:
                    questionMark
                    Text("Вопрос").foregroundStyle(NotchStyle.orange)
                case .computer:
                    if let cursor = snapshot.computerUse.first {
                        cursorIcon(cursor, size: 16)
                        Text(cursor.application).lineLimit(1)
                    }
                case .completed:
                    checkMark
                    Text(snapshot.unreadCompletions.count, format: .number)
                    Text("готово").foregroundStyle(NotchStyle.secondary)
                case .meeting:
                    if let meeting = snapshot.meeting {
                        Text("Созвон")
                        minutes(until: meeting.start)
                            .foregroundStyle(NotchStyle.secondary)
                    }
                }
            }
            .font(NotchStyle.text(12.5, weight: .semibold).monospacedDigit())
            .padding(.horizontal, 8)
            .lineLimit(1)
            .minimumScaleFactor(0.75)
        }
    }

    @ViewBuilder
    private func detail(_ surface: NotchSurface) -> some View {
        switch surface {
        case .widget(.agents): agentList
        case .widget(.question): question
        case .widget(.computer): computer
        case .widget(.completed): completed
        case .widget(.meeting): meetingView
        case .chat(let id):
            if let agent = snapshot.agents.first(where: { $0.id == id }) {
                chat(agent)
            } else {
                agentList
            }
        }
    }

    private var agentList: some View {
        VStack(spacing: 0) {
            header("Агенты", counts)
            if referenceDate != nil {
                rows
                    .frame(height: 300, alignment: .top)
                    .clipped()
            } else {
                ScrollView {
                    rows.padding(.bottom, 30)
                }
                .scrollIndicators(.hidden)
                .frame(height: 300)
                .mask(LinearGradient(stops: [.init(color: .black, location: 0.85),
                                             .init(color: .clear, location: 1)], startPoint: .top, endPoint: .bottom))
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, 6)
    }

    private var counts: String {
        let working = "\(snapshot.workingCount) в работе"
        return snapshot.waitingCount > 0 ? working + " · \(snapshot.waitingCount) ждёт" : working
    }

    private var rows: some View {
        VStack(spacing: 0) {
            ForEach(snapshot.agents) { agent in
                agentRow(agent)
            }
        }
    }

    private func agentRow(_ agent: NotchAgent) -> some View {
        Button { select(agent) } label: {
            HStack(alignment: .top, spacing: 11) {
                ModelMark(provider: agent.provider).padding(.top, 1)
                VStack(alignment: .leading, spacing: 2) {
                    Text(agent.name).font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(1)
                    (Text(agent.status).foregroundColor(agent.needsReply ? NotchStyle.orange : .white)
                     + Text(metadataSuffix(agent)).foregroundColor(NotchStyle.secondary))
                        .font(NotchStyle.text(12)).lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                elapsed(since: agent.startedAt)
            }
            .padding(.vertical, 9)
            .padding(.horizontal, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(NotchRowStyle())
    }

    private func chat(_ agent: NotchAgent) -> some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack {
                Button(action: back) {
                    Label("Агенты", systemImage: "chevron.left")
                        .foregroundStyle(NotchStyle.secondary)
                        .font(NotchStyle.text(12.5))
                        .padding(.horizontal, 8)
                        .frame(height: 28)
                }
                .buttonStyle(.plain)
                Spacer()
                elapsed(since: agent.startedAt).padding(.horizontal, 10)
            }
            HStack(alignment: .top, spacing: 11) {
                ModelMark(provider: agent.provider).padding(.top, 2)
                VStack(alignment: .leading, spacing: 3) {
                    Text(agent.name).font(NotchStyle.text(15, weight: .semibold)).lineLimit(1)
                    Text(metadata(agent)).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                    if let about = agent.about, !about.isEmpty {
                        Text(about)
                            .font(NotchStyle.text(12.5)).foregroundStyle(NotchStyle.secondary)
                            .lineLimit(3).padding(.top, 6)
                    }
                }
            }
            .padding(.horizontal, 10)
            if !agent.steps.isEmpty {
                VStack(spacing: 9) {
                    ForEach(Array(agent.steps.enumerated()), id: \.offset) { index, step in
                        let current = index == agent.steps.count - 1
                        HStack(spacing: 12) {
                            Circle().fill(current ? NotchStyle.lime : Color(white: 0.23))
                                .frame(width: 7, height: 7)
                                .shadow(color: current ? NotchStyle.lime.opacity(0.3) : .clear, radius: 3)
                            Text(step.label)
                                .foregroundStyle(current ? .white : NotchStyle.secondary)
                                .lineLimit(1)
                            Spacer()
                            Text(current ? "сейчас" : step.at.formatted(.dateTime.hour().minute()))
                                .foregroundStyle(NotchStyle.tertiary)
                        }
                        .font(NotchStyle.text(12.5).monospacedDigit())
                    }
                }
                .background(alignment: .leading) {
                    Rectangle().fill(NotchStyle.fill).frame(width: 1).offset(x: 3)
                }
                .padding(.horizontal, 10)
                .padding(.top, 2)
            }
            if let target = agent.target, target.url != nil {
                action("Открыть чат", primary: true) { openChat(target) }.padding(.horizontal, 10)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, 6)
    }

    private var question: some View {
        let agent = snapshot.agents.first(where: \.needsReply)
        let permission = snapshot.permissions.first
        return VStack(alignment: .leading, spacing: 8) {
            header(agent?.name ?? permission?.name ?? "Вопрос", agent.map(metadata) ?? "")
            VStack(alignment: .leading, spacing: 8) {
                Text(agent?.about ?? agent?.status ?? permission?.name ?? "Ждёт ответа")
                    .font(NotchStyle.text(12.5)).lineLimit(2)
                if let target = agent?.target, target.url != nil {
                    action("Открыть чат", primary: true) { openChat(target) }
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(NotchStyle.fill, in: .rect(cornerRadius: 10))
            .padding(.horizontal, 10)
        }
        .padding(.horizontal, 10)
        .padding(.top, 6)
    }

    private var computer: some View {
        let cursor = snapshot.computerUse.first
        let agent = cursor.flatMap { cursor in snapshot.agents.first { $0.id == cursor.id } }
        return VStack(alignment: .leading, spacing: 8) {
            header(agent?.name ?? cursor?.label ?? "Computer use", agent.map(metadata) ?? "")
            HStack(spacing: 12) {
                if let cursor {
                    cursorIcon(cursor, size: 44)
                        .frame(width: 136, height: 84)
                        .background(NotchStyle.fill, in: .rect(cornerRadius: 8))
                }
                VStack(alignment: .leading, spacing: 6) {
                    Text("Сейчас").font(NotchStyle.text(12)).foregroundStyle(NotchStyle.tertiary)
                    Text(agent?.status ?? cursor?.application ?? "Computer use")
                        .font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(2)
                    Text(cursor?.application ?? "").font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                }
            }
            .padding(.horizontal, 10)
            HStack(spacing: 6) {
                if let target = agent?.target, target.url != nil {
                    action("Смотреть") { openChat(target) }
                }
                action("Остановить агент", perform: stopComputerUse)
            }
            .padding(.horizontal, 10)
        }
        .padding(.horizontal, 10)
        .padding(.top, 6)
    }

    private var completed: some View {
        VStack(spacing: 0) {
            header("Готово", "не просмотрено")
            let items = Array(snapshot.unreadCompletions.prefix(2))
            ForEach(items) { item in
                Button {
                    if let target = item.target { openChat(target) }
                } label: {
                    HStack(alignment: .top, spacing: 11) {
                        checkMark
                        VStack(alignment: .leading, spacing: 2) {
                            Text(item.name).font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(1)
                            Text(snapshot.spaceName(item.id.workspace))
                                .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(1)
                        }
                        Spacer()
                        elapsed(since: item.date)
                    }
                    .padding(.vertical, 9).padding(.horizontal, 10).contentShape(Rectangle())
                }
                .buttonStyle(NotchRowStyle())
                .disabled(item.target?.url == nil)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, 6)
    }

    @ViewBuilder
    private var meetingView: some View {
        if let meeting = snapshot.meeting {
            VStack(alignment: .leading, spacing: 8) {
                header(meeting.title, meeting.start.formatted(.dateTime.hour().minute())
                       + "–" + meeting.end.formatted(.dateTime.hour().minute()))
                HStack(spacing: 4) {
                    Text("Через")
                    minutes(until: meeting.start)
                }
                .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                .padding(.horizontal, 10)
                if let url = meeting.url {
                    action("Подключиться", primary: true) { openMeeting(url) }.padding(.horizontal, 10)
                }
            }
            .padding(.horizontal, 10)
            .padding(.top, 6)
        }
    }

    private func peekView(_ alert: NotchPeek) -> some View {
        HStack(spacing: 10) {
            if alert.kind == .completion { checkMark }
            else { questionMark }
            Text(alert.title).font(NotchStyle.text(13, weight: .semibold)).lineLimit(1)
            Spacer(minLength: 0)
            Text(alert.subtitle).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(1)
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 4)
        .frame(width: metrics.peekWidth, height: 44)
    }

    private func header(_ title: String, _ detail: String) -> some View {
        HStack {
            Text(title).font(NotchStyle.text(12.5, weight: .semibold)).lineLimit(1)
            Spacer()
            Text(detail).font(NotchStyle.text(12).monospacedDigit()).foregroundStyle(NotchStyle.tertiary).lineLimit(1)
        }
        .padding(.horizontal, 10)
        .frame(height: 28)
    }

    private func action(_ title: String, primary: Bool = false, perform: @escaping () -> Void) -> some View {
        Button(action: perform) {
            Text(title)
                .font(NotchStyle.text(12, weight: .medium))
                .foregroundStyle(primary ? .black : .white)
                .padding(.horizontal, 11)
                .frame(height: 26)
                .background(primary ? .white : NotchStyle.activeFill, in: .rect(cornerRadius: 7))
        }
        .buttonStyle(.plain)
    }

    private func metadata(_ agent: NotchAgent) -> String {
        [snapshot.spaceName(agent.id.workspace), agent.model ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    private func metadataSuffix(_ agent: NotchAgent) -> String {
        let metadata = metadata(agent)
        return metadata.isEmpty ? "" : " · " + metadata
    }

    private func elapsed(since start: Date?) -> some View {
        NotchMinutes(date: start, countdown: false, reference: referenceDate)
            .font(NotchStyle.text(12).monospacedDigit())
            .foregroundStyle(NotchStyle.tertiary)
            .lineLimit(1)
    }

    private func minutes(until start: Date) -> some View {
        NotchMinutes(date: start, countdown: true, reference: referenceDate)
    }

    private var questionMark: some View {
        Text("?").font(NotchStyle.text(10.5, weight: .bold)).foregroundStyle(.black)
            .frame(width: 16, height: 16).background(NotchStyle.orange, in: Circle()).accessibilityHidden(true)
    }

    private var checkMark: some View {
        Image(systemName: "checkmark").font(.system(size: 8, weight: .semibold)).foregroundStyle(.black)
            .frame(width: 16, height: 16).background(NotchStyle.green, in: Circle()).accessibilityHidden(true)
    }

    private func cursorIcon(_ cursor: NotchComputerUse, size: CGFloat) -> some View {
        Group {
            if let icon = cursor.icon { Image(nsImage: icon).resizable().scaledToFit() }
            else {
                Image(systemName: "macwindow").font(.system(size: size * 0.58, weight: .semibold))
                    .foregroundStyle(Color(nsColor: cursor.color))
            }
        }
        .frame(width: size, height: size)
        .accessibilityHidden(true)
    }
}

private struct NotchMinutes: View {
    let date: Date?
    let countdown: Bool
    let reference: Date?

    var body: some View {
        if let date {
            if let reference {
                Text(format(date, reference))
            } else {
                TimelineView(.periodic(from: date, by: 60)) { context in
                    Text(format(date, context.date))
                }
            }
        }
    }

    private func format(_ date: Date, _ now: Date) -> String {
        let interval = countdown ? date.timeIntervalSince(now) : now.timeIntervalSince(date)
        let minutes = max(0, Int(countdown ? ceil(interval / 60) : floor(interval / 60)))
        return minutes == 0 ? "сейчас" : "\(minutes) мин"
    }
}

private struct NotchRowStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        RowHighlight(pressed: configuration.isPressed) { configuration.label }
    }

    private struct RowHighlight<Content: View>: View {
        let pressed: Bool
        @ViewBuilder let content: () -> Content
        @State private var hovering = false

        var body: some View {
            content()
                .background(pressed ? NotchStyle.activeFill : hovering ? NotchStyle.fill : .clear, in: .rect(cornerRadius: 11))
                .onHover { hovering = $0 }
        }
    }
}

private struct ModelMark: View {
    let provider: String?

    var body: some View {
        if provider == "claude" {
            Path { p in
                let rays = [(8.0, 1.6, 8.0, 5.6), (8, 10.4, 8, 14.4), (1.6, 8, 5.6, 8), (10.4, 8, 14.4, 8),
                            (3.5, 3.5, 6.3, 6.3), (9.7, 9.7, 12.5, 12.5), (12.5, 3.5, 9.7, 6.3), (6.3, 9.7, 3.5, 12.5)]
                for (x, y, endX, endY) in rays {
                    p.move(to: CGPoint(x: x, y: y))
                    p.addLine(to: CGPoint(x: endX, y: endY))
                }
            }
            .stroke(Color(red: 217 / 255, green: 119 / 255, blue: 87 / 255), style: StrokeStyle(lineWidth: 1.9, lineCap: .round))
            .frame(width: 16, height: 16)
            .accessibilityHidden(true)
        } else {
            Image(systemName: provider == "codex" ? "terminal" : "sparkles")
                .font(.system(size: 8, weight: .semibold))
                .foregroundStyle(provider == "codex" ? .black : .white)
                .frame(width: 16, height: 16)
                .background(provider == "codex" ? Color.white : NotchStyle.activeFill, in: .rect(cornerRadius: 4.5))
                .accessibilityHidden(true)
        }
    }
}
