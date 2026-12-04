import SwiftUI

struct NotchActionLabel: View {
    let title: String
    let primary: Bool

    var body: some View {
        Text(title)
            .font(NotchStyle.text(12, weight: .medium))
            .foregroundStyle(primary ? .black : .white)
            .lineLimit(1)
            .padding(.horizontal, 11)
            .frame(height: 26)
            .background(primary ? .white : NotchStyle.activeFill, in: Capsule())
    }
}

struct NotchQuestionForm: View {
    let question: NotchQuestion
    let status: NotchAnswerStatus?
    let showFirstQuestion: Bool
    let send: ([NotchItemAnswer]) -> Void

    @State private var choices: [Int: Set<Int>] = [:]
    @State private var text: [Int: String] = [:]

    private var blocked: Bool { status == .sending || status == .accepted }

    private var answers: [NotchItemAnswer] {
        question.gate.items.indices.map { index in
            let draft = text[index, default: ""].trimmingCharacters(in: .whitespacesAndNewlines)
            return draft.isEmpty
                ? .init(i: index, choices: choices[index, default: []].sorted())
                : .init(i: index, choices: [], text: draft)
        }
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if !blocked {
                ViewThatFits(in: .vertical) {
                    fields.fixedSize(horizontal: false, vertical: true)
                    ScrollView { fields }.scrollIndicators(.hidden)
                }
                .frame(maxHeight: 266, alignment: .top)
            }
            switch status {
            case .sending:
                Label("Отправляем ответ", systemImage: "ellipsis")
                    .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
            case .accepted:
                Label("Ответ отправлен", systemImage: "checkmark")
                    .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
            case .unconfirmed:
                Text("Ответ не подтверждён. Можно повторить.")
                    .font(NotchStyle.text(12)).foregroundStyle(NotchStyle.secondary)
            case nil:
                EmptyView()
            }
        }
    }

    private var fields: some View {
        VStack(alignment: .leading, spacing: 9) {
            ForEach(Array(question.gate.items.enumerated()), id: \.offset) { index, item in
                VStack(alignment: .leading, spacing: 5) {
                    if showFirstQuestion || index > 0 {
                        Text(item.text).font(NotchStyle.text(13, weight: .semibold)).lineLimit(5)
                    }
                    if !item.options.isEmpty {
                        ViewThatFits(in: .horizontal) {
                            HStack(spacing: 6) { options(item, index: index) }
                            VStack(alignment: .leading, spacing: 4) { options(item, index: index) }
                        }
                    }
                    TextField("Свой ответ", text: Binding(
                        get: { text[index, default: ""] },
                        set: { value in
                            text[index] = String(value.unicodeScalars.prefix(2000))
                            if !value.isEmpty { choices[index] = [] }
                        }
                    ))
                    .font(NotchStyle.text(12))
                    .textFieldStyle(.plain)
                    .padding(.horizontal, 9)
                    .frame(height: 28)
                    .background(NotchStyle.fill, in: RoundedRectangle(cornerRadius: 8))
                    .onSubmit(submit)
                }
            }
            if question.accepts(answers) {
                Button(action: submit) { NotchActionLabel(title: "Отправить", primary: true) }
                    .buttonStyle(.plain)
            }
        }
    }

    private func options(_ item: NotchGate.Item, index: Int) -> some View {
        ForEach(Array(item.options.enumerated()), id: \.offset) { optionIndex, option in
            let selected = choices[index, default: []].contains(optionIndex)
            Button {
                if question.acceptsOneClick {
                    send([.init(i: index, choices: [optionIndex])])
                } else {
                    text[index] = ""
                    if item.multi {
                        if selected { choices[index, default: []].remove(optionIndex) }
                        else { choices[index, default: []].insert(optionIndex) }
                    } else {
                        choices[index] = [optionIndex]
                    }
                }
            } label: {
                NotchActionLabel(title: option.label, primary: selected || question.acceptsOneClick && optionIndex == 0)
            }
            .buttonStyle(.plain)
            .accessibilityAddTraits(selected ? .isSelected : [])
        }
    }

    private func submit() {
        guard !blocked, question.accepts(answers) else { return }
        send(answers)
    }
}
