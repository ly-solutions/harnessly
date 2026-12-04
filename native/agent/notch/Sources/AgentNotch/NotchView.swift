import AppKit
import SwiftUI
import UniformTypeIdentifiers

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
    var openDraft: (DesktopChatTarget, NotchGateDraft) -> Void = { _, _ in }
    var stopComputerUse: () -> Void = {}
    var openLink: (URL) -> Void = { _ in }
    var updateAction: (NotchUpdateAction, String) -> Void = { _, _ in }
    var canUpdate = false
    var desktopDecision: (NotchDesktopRequest, NotchDesktopDecision) -> Void = { _, _ in }
    var answerQuestion: (NotchQuestion, [NotchItemAnswer]) -> Void = { _, _ in }
    var dropFile: ([NSItemProvider]) -> Bool = { _ in false }
    var attachFileDrop: (NotchDropTarget) -> Void = { _ in }
    var cancelFileDrop: () -> Void = {}

    @State private var activeTab = NotchTab.agents
    @State private var dropHovered = false
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var desktopRequest: NotchDesktopRequest? { surface == nil ? snapshot.desktopRequests.first : nil }
    private var alert: NotchPeek? { surface == nil && desktopRequest == nil ? peek : nil }
    private var update: NotchUpdate? { surface == nil && desktopRequest == nil && alert == nil ? snapshot.update : nil }
    private var compact: Bool { surface == nil && desktopRequest == nil && alert == nil && update == nil }
    private var live: Bool { visible && referenceDate == nil && !reduceMotion }
    private var wingWidths: (CGFloat, CGFloat) {
        metrics.wings(wingWidth(left, leading: true), wingWidth(right, leading: false))
    }
    private var width: CGFloat {
        if let surface { return metrics.width(for: contentWidth(surface)) }
        if let desktopRequest { return metrics.width(for: requestWidth(desktopRequest)) }
        if let alert {
            if alert.kind == .reply, questionForPeek(alert) != nil { return metrics.width(for: 400) }
            let text = alert.kind == .reply
                ? [questionPeekText(alert)]
                : [alert.title, alert.subtitle, alert.kind == .completion ? snapshot.completion?.answer ?? "" : ""]
            let minimum: CGFloat = alert.kind == .completion && !(snapshot.completion?.artifacts.isEmpty ?? true) ? 330 : 270
            return metrics.width(for: fittedWidth(text, padding: 88, minimum: minimum, maximum: alert.width))
        }
        if let update {
            return metrics.width(for: fittedWidth([update.note], padding: 72, minimum: 300, maximum: 380))
        }
        return metrics.centerWidth + wingWidths.0 + wingWidths.1
    }

    private func contentWidth(_ surface: NotchSurface) -> CGFloat {
        switch surface {
        case .widget(.agents), .widget(.inbox):
            let agentLines = snapshot.agents.flatMap { agent in
                [agent.name, agent.gate?.items.first?.text ?? activityLabel(agent)]
            }
            let rows = agentLines + snapshot.inbox.map(\.title) + snapshot.unreadCompletions.map(\.name)
            return fittedWidth(rows, padding: 105, minimum: 376, maximum: surface.width)
        case .chat(let id):
            let agent = snapshot.agents.first { $0.id == id }
            let lines = [agent?.name ?? "", agent?.about ?? ""] + (agent?.gate?.items.map(\.text) ?? [])
            return fittedWidth(lines, padding: 64, minimum: 360, maximum: surface.width)
        case .widget(.question):
            if let request = snapshot.desktopRequests.first { return requestWidth(request) }
            let text = snapshot.agents.first(where: \.needsReply)?.gate?.items.first?.text ?? snapshot.permissions.first?.name ?? ""
            return fittedWidth([text], padding: 62, minimum: 330, maximum: surface.width)
        case .widget(.computer):
            return fittedWidth([snapshot.computerUse.first?.application ?? ""], padding: 205, minimum: 320, maximum: surface.width)
        case .widget(.limits):
            return fittedWidth(snapshot.limits.map { limitLabel($0) }, padding: 205, minimum: 320, maximum: surface.width)
        case .request(let id):
            return snapshot.desktopRequests.first(where: { $0.id == id }).map(requestWidth) ?? surface.width
        case .fileDrop:
            return fittedWidth(snapshot.dropTargets.map(\.name) + [snapshot.fileDrop?.file?.name ?? ""],
                               padding: 86, minimum: 332, maximum: surface.width)
        }
    }

    private func requestWidth(_ request: NotchDesktopRequest) -> CGFloat {
        fittedWidth([request.title], padding: 64, minimum: 330, maximum: 400)
    }

    private func fittedWidth(_ labels: [String], padding: CGFloat, minimum: CGFloat, maximum: CGFloat) -> CGFloat {
        let widest = labels.map { textWidth($0) }.max() ?? 0
        return min(maximum, max(minimum, widest + padding))
    }

    private func textWidth(_ text: String) -> CGFloat {
        let font = NSFont.systemFont(ofSize: 13, weight: .semibold)
        return ceil(text.size(withAttributes: [.font: font]).width)
    }

    private var offset: CGFloat { compact ? (wingWidths.1 - wingWidths.0) / 2 : 0 }

    var body: some View {
        ZStack(alignment: .top) {
            VStack(spacing: 0) {
                Color.clear.frame(height: metrics.topHeight)
                if let surface {
                    detail(surface).id(surface).transition(detailTransition)
                } else if let desktopRequest {
                    desktopRequestView(desktopRequest).transition(detailTransition)
                } else if let alert {
                    peekView(alert).transition(detailTransition)
                } else if let update {
                    updateView(update).transition(detailTransition)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
            .frame(width: width)
            .background {
                GeometryReader { proxy in
                    Rectangle()
                        .fill(.black)
                        .clipShape(NotchMask(width: width, height: proxy.size.height,
                                             radius: compact ? (metrics.floating ? metrics.topHeight / 2 : 10) : (surface == nil ? 20 : 22),
                                             ear: compact && width == metrics.centerWidth ? 0 : 7, floating: metrics.floating))
                        .frame(width: width + 14, height: proxy.size.height)
                        .position(x: width / 2, y: proxy.size.height / 2)
                        .allowsHitTesting(false)
                }
            }
            .background {
                if referenceDate == nil { NotchTrackingArea(onHover: hoverIsland).accessibilityHidden(true) }
            }
            .offset(x: offset)

            if referenceDate == nil {
                zones
                    .offset(x: (wingWidths.1 - wingWidths.0) / 2)
            }
            HStack(spacing: 0) {
                compactWing(left, leading: true).frame(width: wingWidths.0, alignment: .trailing)
                Spacer().frame(width: metrics.centerWidth)
                compactWing(right, leading: false).frame(width: wingWidths.1, alignment: .leading)
            }
            .frame(height: metrics.topHeight)
            .offset(x: (wingWidths.1 - wingWidths.0) / 2)
            .opacity(compact ? 1 : 0)
            .scaleEffect(compact || reduceMotion ? 1 : 0.7)
            .blur(radius: compact || reduceMotion ? 0 : 4)
            .animation(live ? .easeOut(duration: compact ? 0.24 : 0.15).delay(compact ? 0.08 : 0) : nil, value: compact)
            .allowsHitTesting(false)
            .accessibilityHidden(!compact)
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

    private var zones: some View {
        HStack(spacing: 0) {
            if left != nil { zone(.left, width: wingWidths.0, label: "Активность агентов") }
            zone(.center, width: metrics.centerWidth, label: "Агенты и входящие")
            if right != nil { zone(.right, width: wingWidths.1, label: "События") }
        }
        .frame(height: metrics.topHeight + 2)
        .contentShape(Rectangle())
        .overlay(alignment: .bottom) {
            if dropHovered {
                Capsule().fill(NotchStyle.lime).frame(height: 1).allowsHitTesting(false)
            }
        }
        .onDrop(of: [.fileURL], isTargeted: $dropHovered, perform: dropFile)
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

    private func wingWidth(_ widget: NotchWidget?, leading: Bool) -> CGFloat {
        guard widget != nil else { return 0 }
        if leading { return 36 }
        let label = wingText(widget)
        return textWidth(label) + (widget == .limits ? 42 : 22)
    }

    private func wingText(_ widget: NotchWidget?) -> String {
        switch widget {
        case .agents: return "\(snapshot.workingCount) в работе"
        case .question: return count(snapshot.waitingCount, ["вопрос", "вопроса", "вопросов"])
        case .computer: return computerActivity(snapshot.computerUse.first?.activity)
        case .limits: return snapshot.highestLimit.map { percent($0.usedPct) } ?? ""
        case .inbox:
            if snapshot.compactInbox?.kind == "urgent" { return "Срочная задача" }
            return count(snapshot.inbox.filter { $0.kind == "comment" }.count, ["комментарий", "комментария", "комментариев"])
        case nil: return ""
        }
    }

    private func count(_ n: Int, _ words: [String]) -> String {
        let last = n % 10
        let index = (11...14).contains(n % 100) ? 2 : (last == 1 ? 0 : ((2...4).contains(last) ? 1 : 2))
        return "\(n) \(words[index])"
    }

    @ViewBuilder
    private func compactWing(_ widget: NotchWidget?, leading: Bool) -> some View {
        if let widget {
            HStack(spacing: 6) {
                if leading {
                    switch widget {
                    case .agents: OrbitMark(active: live && compact)
                    case .question: waitingMark(snapshot.agents.first(where: \.needsReply)?.provider)
                    case .computer:
                        if let cursor = snapshot.computerUse.first { cursorIcon(cursor, size: 16) }
                    case .inbox: inboxIcon(snapshot.compactInbox, size: 16)
                    case .limits: OrbitMark(active: live && compact)
                    }
                } else {
                    if widget == .limits, let limit = snapshot.highestLimit {
                        quotaRing(limit.usedPct).frame(width: 18, height: 18)
                    }
                    Text(wingText(widget))
                        .foregroundStyle(widget == .limits || (widget == .inbox && snapshot.compactInbox?.kind == "urgent")
                                         ? NotchStyle.red : (widget == .question ? NotchStyle.orange : .white))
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
        case .widget(.agents): hub(activeTab)
        case .widget(.inbox): hub(.inbox)
        case .widget(.question):
            if let request = snapshot.desktopRequests.first {
                desktopRequestView(request)
            } else {
                question
            }
        case .widget(.computer): computer
        case .widget(.limits): limitsView
        case .fileDrop: fileDropView
        case .request(let id):
            if let request = snapshot.desktopRequests.first(where: { $0.id == id }) {
                desktopRequestView(request)
            }
        case .chat(let id):
            if let agent = snapshot.agents.first(where: { $0.id == id }) {
                chat(agent)
            } else {
                hub(.agents)
            }
        }
    }

    private func hub(_ tab: NotchTab) -> some View {
        VStack(spacing: 0) {
            HStack(spacing: 2) {
                ForEach(NotchTab.allCases, id: \.self) { item in
                    Button { activeTab = item; if tab == .inbox && item != .inbox { back() } } label: {
                        HStack(spacing: 5) {
                            Text(item.rawValue)
                            if total(for: item) > 0 {
                                Text(total(for: item), format: .number)
                                    .font(NotchStyle.text(11.5).monospacedDigit())
                                    .foregroundStyle(item == .agents ? NotchStyle.orange : item == .inbox ? NotchStyle.red : NotchStyle.tertiary)
                            }
                        }
                        .font(NotchStyle.text(12.5))
                        .foregroundStyle(tab == item ? .white : NotchStyle.secondary)
                        .padding(.horizontal, 10)
                        .frame(height: 26)
                        .background(tab == item ? NotchStyle.activeFill : .clear, in: Capsule())
                    }
                    .buttonStyle(.plain)
                    .accessibilityAddTraits(tab == item ? .isSelected : [])
                }
                Spacer(minLength: 2)
                Text("\(snapshot.workingCount) в работе")
                    .font(NotchStyle.text(12).monospacedDigit())
                    .foregroundStyle(NotchStyle.tertiary)
                    .lineLimit(1)
            }
            .padding(.bottom, 6)
            ViewThatFits(in: .vertical) {
                hubRows(tab).fixedSize(horizontal: false, vertical: true)
                Group {
                    if referenceDate != nil {
                        hubRows(tab).frame(maxHeight: 296, alignment: .top)
                    } else {
                        ScrollView { hubRows(tab).padding(.bottom, 24) }
                            .scrollIndicators(.hidden)
                    }
                }
                .frame(height: 296)
                .clipped()
                .mask(LinearGradient(stops: [.init(color: .black, location: 0.88),
                                             .init(color: .clear, location: 1)], startPoint: .top, endPoint: .bottom))
            }
            .frame(maxHeight: 296, alignment: .top)
        }
        .padding(.horizontal, 12).padding(.top, 6).padding(.bottom, 12)
    }

    private func total(for tab: NotchTab) -> Int {
        switch tab {
        case .agents: snapshot.waitingCount
        case .inbox: snapshot.inbox.count
        case .completed: snapshot.unreadCompletions.count
        }
    }

    @ViewBuilder
    private func hubRows(_ tab: NotchTab) -> some View {
        switch tab {
        case .agents:
            if snapshot.agents.isEmpty {
                empty("Нет активных агентов")
            } else {
                VStack(spacing: 0) {
                    ForEach(snapshot.agents) { agent in agentRow(agent) }
                }
            }
        case .inbox:
            if snapshot.inbox.isEmpty {
                empty("Новых входящих нет")
            } else {
                VStack(spacing: 0) {
                    ForEach(Array(snapshot.inbox.enumerated()), id: \.offset) { _, item in inboxRow(item) }
                }
            }
        case .completed:
            if snapshot.unreadCompletions.isEmpty {
                empty("Новых ответов нет")
            } else {
                VStack(spacing: 0) {
                    ForEach(snapshot.unreadCompletions) { item in
                        completionCard(item, peek: false)
                            .padding(.horizontal, 8).padding(.vertical, 8)
                    }
                }
            }
        }
    }

    private func empty(_ label: String) -> some View {
        Text(label).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.tertiary)
            .frame(maxWidth: .infinity, alignment: .leading).padding(8)
    }

    private func activityLabel(_ agent: NotchAgent) -> String {
        agent.needsReply || agent.status == "Нет связи с машиной" ? agent.status : "Работает"
    }

    private func agentRow(_ agent: NotchAgent) -> some View {
        VStack(alignment: .leading, spacing: 5) {
            Button { select(agent) } label: {
                HStack(alignment: .top, spacing: 12) {
                    if agent.needsReply { waitingMark(agent.provider) }
                    else { ModelMark(provider: agent.provider) }
                    VStack(alignment: .leading, spacing: 4) {
                        Text(agent.name).font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(1)
                        if let gate = agent.gate, let item = gate.items.first {
                            Text(item.text).font(NotchStyle.text(13)).lineLimit(2)
                        } else {
                            Text(activityLabel(agent)).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    VStack(alignment: .trailing, spacing: 4) {
                        elapsed(since: agent.startedAt)
                        Text(snapshot.spaceName(agent.id.workspace)).font(NotchStyle.text(12))
                            .foregroundStyle(NotchStyle.tertiary).lineLimit(1)
                    }
                }
                .contentShape(Rectangle())
            }
            .buttonStyle(NotchRowStyle())
            if let question = agent.question, let item = question.gate.items.first {
                if snapshot.answers[question.id] == .sending {
                    Text("Отправляем ответ")
                        .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).padding(.leading, 28)
                } else if snapshot.answers[question.id] == .accepted {
                    Text("Ответ отправлен")
                        .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).padding(.leading, 28)
                } else if question.acceptsOneClick {
                    ViewThatFits(in: .horizontal) {
                        HStack(spacing: 6) { questionOptions(question, item: item) }
                        VStack(alignment: .leading, spacing: 4) { questionOptions(question, item: item) }
                    }
                    .padding(.leading, 28)
                } else {
                    action("Ответить") { select(agent) }.padding(.leading, 28)
                }
            } else if let gate = agent.gate, let item = gate.items.first, let target = agent.target, target.url != nil {
                gateOptions(item, index: 0, gate: gate, target: target)
                    .padding(.leading, 28)
            }
        }
        .padding(.vertical, 10).padding(.horizontal, 8)
    }

    private func chat(_ agent: NotchAgent) -> some View {
        panel {
            HStack {
                Button {
                    activeTab = .agents
                    back()
                } label: {
                    Label("Агенты", systemImage: "chevron.left")
                        .font(NotchStyle.text(12.5)).foregroundStyle(NotchStyle.secondary)
                }.buttonStyle(.plain)
                Spacer()
                elapsed(since: agent.startedAt)
                Text(snapshot.spaceName(agent.id.workspace)).font(NotchStyle.text(12))
                    .foregroundStyle(NotchStyle.tertiary)
            }.padding(.horizontal, 8).frame(height: 30)
            HStack(alignment: .top, spacing: 12) {
                if agent.needsReply { waitingMark(agent.provider) }
                else { ModelMark(provider: agent.provider) }
                VStack(alignment: .leading, spacing: 7) {
                    Text(agent.name).font(NotchStyle.text(15, weight: .semibold)).lineLimit(1)
                    if let about = agent.about, !about.isEmpty {
                        Text(about).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(3)
                    }
                    if let question = agent.question {
                        questionForm(question, showFirstQuestion: true)
                    } else if let gate = agent.gate { gateDetails(gate, target: agent.target) }
                    else {
                        let description = agent.needsReply ? agent.status :
                            "Работает. Здесь появится финальный ответ или вопрос, если понадобишься."
                        Text(description).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.tertiary)
                    }
                    if let target = agent.target, target.url != nil {
                        action("Открыть чат", primary: true) { openChat(target) }
                    }
                }
                Spacer(minLength: 0)
            }.padding(.horizontal, 8)
        }
    }

    private func questionOptions(_ question: NotchQuestion, item: NotchGate.Item) -> some View {
        ForEach(Array(item.options.enumerated()), id: \.offset) { index, option in
            action(option.label, primary: index == 0) {
                answerQuestion(question, [.init(i: 0, choices: [index])])
            }
        }
    }

    private func questionForm(_ question: NotchQuestion, showFirstQuestion: Bool) -> some View {
        NotchQuestionForm(question: question, status: snapshot.answers[question.id],
                          showFirstQuestion: showFirstQuestion) { answers in
            answerQuestion(question, answers)
        }.id(question.id)
    }

    private func gateDetails(_ gate: NotchGate, target: DesktopChatTarget?) -> some View {
        VStack(alignment: .leading, spacing: 7) {
            ForEach(Array(gate.items.enumerated()), id: \.offset) { index, item in
                Text(item.text).font(NotchStyle.text(15, weight: .semibold)).lineLimit(5)
                if let target, target.url != nil {
                    gateOptions(item, index: index, gate: gate, target: target)
                }
            }
        }
    }

    private func gateOptions(_ item: NotchGate.Item, index: Int, gate: NotchGate, target: DesktopChatTarget) -> some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 6) { options(item, index: index, gate: gate, target: target) }
            VStack(alignment: .leading, spacing: 4) { options(item, index: index, gate: gate, target: target) }
        }
    }

    private func options(_ item: NotchGate.Item, index: Int, gate: NotchGate, target: DesktopChatTarget) -> some View {
        ForEach(Array(item.options.enumerated()), id: \.offset) { position, option in
            action(option.label, primary: position == 0) {
                openDraft(target, .init(gateID: gate.id, item: index, optionID: option.id))
            }
            .accessibilityHint("Открыть чат с черновиком")
        }
    }

    private var question: some View {
        Group {
            if let agent = snapshot.agents.first(where: \.needsReply) {
                chat(agent)
            } else {
                panel {
                    header("Нужен ответ", "")
                    empty(snapshot.permissions.first?.name ?? "Откройте окно запроса")
                }
            }
        }
    }

    private func inboxRow(_ item: NotchInboxItem) -> some View {
        Button { if let url = item.url { openLink(url) } } label: {
            HStack(alignment: .top, spacing: 12) {
                inboxIcon(item, size: 16)
                VStack(alignment: .leading, spacing: 4) {
                    Text(item.title).font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(2)
                    Text(item.text ?? inboxLabel(item.kind))
                        .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(2)
                }
                Spacer(minLength: 2)
                elapsed(since: Date(timeIntervalSince1970: Double(item.at) / 1000))
            }
            .padding(.vertical, 10).padding(.horizontal, 8).contentShape(Rectangle())
        }
        .buttonStyle(NotchRowStyle())
        .disabled(item.url == nil)
    }

    private func completionCard(_ item: NotchCompletion, peek: Bool) -> some View {
        HStack(alignment: .top, spacing: 12) {
            ModelMark(provider: item.provider)
            VStack(alignment: .leading, spacing: 6) {
                Text(peek ? "\(item.name) · готово" : item.name)
                    .font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(2)
                if let answer = item.answer, !answer.isEmpty {
                    Text(answer).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                        .lineLimit(peek ? 3 : 6)
                }
                if !item.artifacts.isEmpty {
                    HStack(spacing: 8) {
                        ForEach(Array(item.artifacts.prefix(2).enumerated()), id: \.offset) { _, artifact in
                            artifactTile(artifact, target: item.target)
                        }
                    }
                } else if let target = item.target, target.url != nil {
                    action("Открыть чат") { openChat(target) }
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            if !peek { elapsed(since: item.date) }
        }
    }

    private func artifactTile(_ artifact: NotchArtifact, target: DesktopChatTarget?) -> some View {
        Button {
            if let url = artifact.url { openLink(url) }
            else if let target { openChat(target) }
        } label: {
            VStack(alignment: .leading, spacing: 4) {
                Image(systemName: artifactSymbol(artifact.kind))
                    .font(.system(size: 20)).foregroundStyle(Color(white: 0.22))
                    .frame(maxWidth: .infinity).frame(height: 52)
                    .background(Color(white: 0.95), in: .rect(cornerRadius: 6))
                Text(artifact.title).font(NotchStyle.text(11.5, weight: .medium)).lineLimit(1)
                Text(artifactLabel(artifact.kind)).font(NotchStyle.text(11))
                    .foregroundStyle(NotchStyle.tertiary).lineLimit(1)
            }
            .padding(6).frame(maxWidth: 132, alignment: .leading)
            .background(NotchStyle.fill, in: .rect(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .disabled(artifact.url == nil && target?.url == nil)
    }

    private func artifactSymbol(_ kind: String) -> String {
        switch kind {
        case "design": "rectangle.3.group"
        case "delivery": "arrow.down.doc"
        case "board": "square.on.square"
        case "mr": "arrow.triangle.branch"
        default: "doc.text"
        }
    }

    private func artifactLabel(_ kind: String) -> String {
        switch kind {
        case "design": "макет"
        case "delivery": "файл"
        case "board": "доска"
        case "mr": "мерж-реквест"
        case "stand": "стенд"
        default: "документ"
        }
    }

    private var computer: some View {
        let cursor = snapshot.computerUse.first
        let agent = cursor.flatMap { cursor in snapshot.agents.first { $0.id == cursor.id } }
        return panel {
            header(cursor.map { "Агент работает в \($0.application)" } ?? "Computer use",
                   agent.map { snapshot.spaceName($0.id.workspace) } ?? "")
            HStack(alignment: .center, spacing: 12) {
                if let cursor, cursor.icon != nil {
                    cursorIcon(cursor, size: 34)
                        .frame(width: 110, height: 72)
                        .background(NotchStyle.fill, in: .rect(cornerRadius: 8))
                        .overlay { RoundedRectangle(cornerRadius: 8).strokeBorder(NotchStyle.lime.opacity(0.65)) }
                }
                VStack(alignment: .leading, spacing: 5) {
                    Text(computerActivity(cursor?.activity)).font(NotchStyle.text(13.5, weight: .semibold))
                    Text(agent?.name ?? cursor?.label ?? "")
                        .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
                }
                Spacer(minLength: 0)
            }.padding(.horizontal, 8)
            HStack(spacing: 6) {
                if let target = agent?.target, target.url != nil {
                    action("Смотреть") { openChat(target) }
                }
                action("Остановить агент", perform: stopComputerUse)
            }.padding(.horizontal, 8)
        }
    }

    private var limitsView: some View {
        panel {
            header("Лимиты", snapshot.highestLimit.map { "сброс в " + resetTime($0.resetsAt) } ?? "")
            let limits = orderedLimits()
            if limits.isEmpty { empty("Нет свежих замеров") }
            ForEach(Array(limits.enumerated()), id: \.offset) { _, limit in
                HStack(spacing: 10) {
                    ModelMark(provider: limit.provider)
                    VStack(spacing: 5) {
                        HStack {
                            Text(limitLabel(limit))
                            Spacer()
                            Text(percent(limit.usedPct)).monospacedDigit()
                        }.font(NotchStyle.text(13))
                        GeometryReader { proxy in
                            Capsule().fill(NotchStyle.fill).overlay(alignment: .leading) {
                                Capsule().fill(quotaColor(limit.usedPct))
                                    .frame(width: proxy.size.width * min(100, max(0, limit.usedPct)) / 100)
                            }
                        }.frame(height: 3)
                    }
                }.padding(.horizontal, 8).padding(.bottom, 3)
            }
        }
    }

    private func orderedLimits() -> [NotchLimit] {
        let modelLimits = snapshot.limits.filter { $0.model != nil }
        let accountsWithoutModels = snapshot.limits.filter { account in
            account.model == nil && !modelLimits.contains { $0.provider == account.provider && $0.machineId == account.machineId }
        }
        let options = modelLimits + accountsWithoutModels
        var seen = Set<String>()
        return Array(options.sorted { $0.usedPct > $1.usedPct }.filter {
            seen.insert("\($0.workspaceID ?? "")/\($0.machineId)/\($0.provider)/\($0.model ?? "")").inserted
        }.prefix(5))
    }

    @ViewBuilder
    private func peekView(_ alert: NotchPeek) -> some View {
        panel {
            switch alert.kind {
            case .completion:
                if let completion = snapshot.completion {
                    completionCard(completion, peek: true).padding(.horizontal, 8)
                } else {
                    header(alert.title, alert.subtitle)
                }
            case .reply:
                let agent = agentForPeek(alert)
                HStack(spacing: 10) {
                    waitingMark(agent?.provider)
                    VStack(alignment: .leading, spacing: 4) {
                        if let agent {
                            HStack {
                                Text(agent.name).lineLimit(1)
                                Spacer(minLength: 4)
                                if let at = agent.updatedAt ?? agent.startedAt {
                                    Text(NotchStyle.clock(at)).monospacedDigit()
                                }
                            }
                            .font(NotchStyle.text(11.5))
                            .foregroundStyle(NotchStyle.secondary)
                        }
                        Text(questionPeekText(alert))
                            .font(NotchStyle.text(13, weight: .semibold))
                            .lineLimit(1)
                            .minimumScaleFactor(0.78)
                    }.frame(maxWidth: .infinity, alignment: .leading)
                }.padding(.horizontal, 6).frame(minHeight: 30)
                if let question = questionForPeek(alert) {
                    questionForm(question, showFirstQuestion: false).padding(.leading, 34)
                }
            case .inbox:
                if let item = alert.item { inboxRow(item) }
            }
        }
    }

    private func questionForPeek(_ alert: NotchPeek) -> NotchQuestion? {
        agentForPeek(alert)?.question
    }

    private func agentForPeek(_ alert: NotchPeek) -> NotchAgent? {
        snapshot.agents.first { $0.id == alert.agentID }
    }

    private func questionPeekText(_ alert: NotchPeek) -> String {
        guard let question = agentForPeek(alert)?.gate?.items.first?.text, !question.isEmpty else { return alert.title }
        guard let firstLetter = question.firstIndex(where: \.isLetter) else { return question }
        var title = question
        title.replaceSubrange(firstLetter...firstLetter, with: question[firstLetter].uppercased())
        return title
    }

    private func updateView(_ update: NotchUpdate) -> some View {
        panel {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: "arrow.clockwise").frame(width: 16, height: 18)
                VStack(alignment: .leading, spacing: 6) {
                    HStack {
                        Text("Есть обновление harnessly")
                            .font(NotchStyle.text(13.5, weight: .semibold))
                        Spacer()
                        Button { updateAction(.dismiss, update.version) } label: {
                            Image(systemName: "xmark").font(.system(size: 10))
                                .frame(width: 22, height: 22)
                        }.buttonStyle(.plain).accessibilityLabel("Скрыть до следующей версии")
                    }
                    Text([update.version, update.note].filter { !$0.isEmpty }.joined(separator: " · "))
                        .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(3)
                    if canUpdate {
                        HStack(spacing: 6) {
                            action("Перезапустить", primary: true) { updateAction(.restart, update.version) }
                            action("При выходе") { updateAction(.onQuit, update.version) }
                        }
                    }
                }
            }.padding(.horizontal, 8)
        }
    }

    private func desktopRequestView(_ request: NotchDesktopRequest) -> some View {
        panel {
            HStack(alignment: .top, spacing: 12) {
                Image(systemName: request.isPermission ? "lock" : "laptopcomputer")
                    .foregroundStyle(NotchStyle.orange)
                    .frame(width: 18, height: 18)
                    .accessibilityHidden(true)
                VStack(alignment: .leading, spacing: 6) {
                    Text(request.title)
                        .font(NotchStyle.text(13.5, weight: .semibold))
                        .lineLimit(2)
                    let workspace = snapshot.spaceName(request.id.workspace)
                    if !workspace.isEmpty {
                        Text(workspace).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(1)
                    }
                    if case .permission(_, _, let target, let reason) = request.kind {
                        if !target.isEmpty {
                            Text(target).font(NotchStyle.text(12, weight: .medium)).lineLimit(3)
                        }
                        if !reason.isEmpty {
                            Text(reason).font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary).lineLimit(3)
                        }
                    }
                    if request.status == .submitting {
                        HStack(spacing: 6) {
                            ProgressView().controlSize(.small)
                            Text("Подтверждаем выбор").font(NotchStyle.text(12))
                                .foregroundStyle(NotchStyle.secondary)
                        }
                    } else {
                        HStack(spacing: 6) {
                            action(request.isPermission ? "Разрешить" : "Включить", primary: true) {
                                desktopDecision(request, .allow)
                            }
                            action(request.isPermission ? "Нет" : "Не сейчас") { desktopDecision(request, .deny) }
                        }
                    }
                    if request.status == .failed {
                        Text("Не удалось подтвердить выбор. Попробуйте ещё раз.")
                            .font(NotchStyle.text(12))
                            .foregroundStyle(NotchStyle.secondary)
                    }
                }
            }.padding(.horizontal, 8)
        }
    }

    private var fileDropView: some View {
        panel {
            HStack(spacing: 9) {
                Image(systemName: "square.and.arrow.up").foregroundStyle(NotchStyle.lime)
                Text(snapshot.fileDrop?.file?.name ?? "Файл")
                    .font(NotchStyle.text(13.5, weight: .semibold)).lineLimit(1)
                Spacer()
                Button(action: cancelFileDrop) {
                    Image(systemName: "xmark").font(.system(size: 10)).frame(width: 22, height: 22)
                }.buttonStyle(.plain)
                    .accessibilityLabel("Отменить прикрепление")
                    .disabled(snapshot.fileDrop?.attaching == true)
            }
            switch snapshot.fileDrop {
            case .loading:
                Label("Читаем файл", systemImage: "ellipsis").foregroundStyle(NotchStyle.secondary)
            case .attaching:
                Label("Прикрепляем файл к черновику", systemImage: "ellipsis").foregroundStyle(NotchStyle.secondary)
            case .failed(nil):
                Text("Не удалось прочитать файл. Перетащите его ещё раз.").foregroundStyle(NotchStyle.secondary)
            case .ready, .failed:
                if case .failed = snapshot.fileDrop {
                    Text("Не удалось прикрепить файл. Выберите чат ещё раз.").foregroundStyle(NotchStyle.secondary)
                }
                if snapshot.dropTargets.isEmpty {
                    Text("Нет доступных чатов").foregroundStyle(NotchStyle.secondary)
                } else {
                    Text("Прикрепить к черновику").foregroundStyle(NotchStyle.secondary)
                    ViewThatFits(in: .vertical) {
                        fileDropRows.fixedSize(horizontal: false, vertical: true)
                        ScrollView { fileDropRows }.scrollIndicators(.hidden)
                    }.frame(maxHeight: 240, alignment: .top)
                }
            case nil:
                EmptyView()
            }
        }.font(NotchStyle.text(12))
    }

    private var fileDropRows: some View {
        VStack(spacing: 2) {
            ForEach(snapshot.dropTargets) { item in
                Button { attachFileDrop(item) } label: {
                    HStack(spacing: 8) {
                        ModelMark(provider: item.provider)
                        Text(item.name).lineLimit(1)
                        Spacer()
                        Text(snapshot.spaceName(item.id.workspace))
                            .foregroundStyle(NotchStyle.secondary).lineLimit(1)
                    }.contentShape(Rectangle())
                }.buttonStyle(NotchRowStyle())
            }
        }
    }

    private func panel<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        VStack(alignment: .leading, spacing: 8, content: content)
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(.horizontal, 12).padding(.top, 4).padding(.bottom, 12)
    }

    private func header(_ title: String, _ detail: String) -> some View {
        HStack {
            Text(title).font(NotchStyle.text(13, weight: .semibold)).lineLimit(1)
            Spacer()
            Text(detail).font(NotchStyle.text(12).monospacedDigit()).foregroundStyle(NotchStyle.tertiary).lineLimit(1)
        }.padding(.horizontal, 8).frame(height: 30)
    }

    private func action(_ title: String, primary: Bool = false, perform: @escaping () -> Void) -> some View {
        Button(action: perform) { actionLabel(title, primary: primary) }.buttonStyle(.plain)
    }

    private func actionLabel(_ title: String, primary: Bool) -> some View {
        NotchActionLabel(title: title, primary: primary)
    }

    private func elapsed(since start: Date?) -> some View {
        NotchMinutes(date: start, reference: referenceDate)
            .font(NotchStyle.text(12).monospacedDigit())
            .foregroundStyle(NotchStyle.tertiary)
            .lineLimit(1)
    }

    private func waitingMark(_ provider: String?) -> some View {
        ModelMark(provider: provider).overlay { WaitingRing(active: live) }
    }

    private func quotaRing(_ used: Double) -> some View {
        ZStack {
            Circle().strokeBorder(NotchStyle.red.opacity(0.25), lineWidth: 2.5)
            Circle().trim(from: 0, to: min(100, max(0, used)) / 100)
                .stroke(NotchStyle.red, style: StrokeStyle(lineWidth: 2.5, lineCap: .round))
                .padding(1.25)
                .rotationEffect(.degrees(-90))
        }
    }

    private func quotaColor(_ used: Double) -> Color { used >= 80 ? NotchStyle.red : .white }
    private func percent(_ value: Double) -> String { "\(Int(min(100, max(0, value)).rounded()))%" }

    private func resetTime(_ at: Int64) -> String {
        NotchStyle.clock(Date(timeIntervalSince1970: Double(at) / 1000))
    }

    private func limitLabel(_ limit: NotchLimit) -> String {
        if let model = limit.model { return model }
        switch limit.provider {
        case "codex": return "Codex"
        case "claude": return "Claude"
        default: return limit.provider
        }
    }

    private func computerActivity(_ value: NotchComputerActivity?) -> String {
        switch value {
        case .click: "Нажимает"
        case .type: "Вводит текст"
        case nil: "Управляет приложением"
        }
    }

    private func inboxLabel(_ kind: String) -> String {
        switch kind {
        case "comment": "Комментарий"
        case "access_request": "Запрос доступа"
        case "access_decision": "Доступ"
        default: "Срочно"
        }
    }

    @ViewBuilder
    private func inboxIcon(_ item: NotchInboxItem?, size: CGFloat) -> some View {
        if item?.kind == "urgent" {
            Circle().fill(NotchStyle.red).frame(width: 8, height: 8)
                .frame(width: size, height: size)
        } else {
            Image(systemName: item?.kind == "comment" ? "bubble" : "key")
                .font(.system(size: size * 0.72, weight: .semibold)).frame(width: size, height: size)
        }
    }

    @ViewBuilder
    private func cursorIcon(_ cursor: NotchComputerUse, size: CGFloat) -> some View {
        if let icon = cursor.icon {
            Image(nsImage: icon)
                .resizable()
                .scaledToFit()
                .frame(width: size, height: size)
                .accessibilityHidden(true)
        }
    }
}

private struct WaitingRing: View {
    let active: Bool
    @State private var expanded = false

    var body: some View {
        Circle().strokeBorder(NotchStyle.orange, lineWidth: 1.3)
            .frame(width: 21, height: 21)
            .scaleEffect(expanded ? 1.3 : 1)
            .opacity(expanded ? 0.18 : 1)
            .onChange(of: active, initial: true) { _, enabled in
                withAnimation(enabled ? .easeOut(duration: 1.6).repeatForever(autoreverses: false) : nil) {
                    expanded = enabled
                }
            }
    }
}

private struct OrbitMark: View {
    let active: Bool
    @State private var rotated = false

    var body: some View {
        Circle().strokeBorder(.white.opacity(0.22), lineWidth: 1.5)
            .overlay(alignment: .top) {
                Circle().fill(.white).frame(width: 4, height: 4).offset(y: -1.5)
            }
            .frame(width: 16, height: 16)
            .rotationEffect(.degrees(rotated ? 360 : 0))
            .onChange(of: active, initial: true) { _, enabled in
                withAnimation(enabled ? .linear(duration: 1.8).repeatForever(autoreverses: false) : nil) {
                    rotated = enabled
                }
            }
            .accessibilityHidden(true)
    }
}
private struct NotchMinutes: View {
    let date: Date?
    let reference: Date?

    var body: some View {
        if let date {
            if let reference {
                Text(format(date, reference))
            } else {
                TimelineView(.periodic(from: min(date, .now), by: 60)) { context in
                    Text(format(date, context.date))
                }
            }
        }
    }

    private func format(_ date: Date, _ now: Date) -> String {
        let minutes = max(0, Int(floor(now.timeIntervalSince(date) / 60)))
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
