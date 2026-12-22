package dotreport

import (
	"fmt"
	"slices"
	"strings"
)

// Attempt is one synchronous, checked report at the machine boundary. The hub
// still checks what it receives. Stands must accept exactly the artifacts that
// the machine would have forwarded, including on the last allowed correction.
type Attempt struct {
	Report    Report
	Problems  []string
	Remaining int
	Salvaged  bool
}

// RefusedText opens every refusal of a report that its author can correct.
const RefusedText = "Отчёт не принят"

// Problem names one thing wrong with a report: the field, what it must be and a short example, so that the author fixes
// everything in one go.
func Problem(field, want, example string) string {
	if example == "" {
		return field + ": " + want
	}
	return field + ": " + want + ". Пример: " + example
}

// Refusal is the text of a refused report: all its problems at once.
func Refusal(problems []string) string {
	return RefusedText + ". Исправь всё перечисленное за один раз и отправь отчёт снова:\n- " + strings.Join(problems, "\n- ")
}

func CheckAttempt(policy Policy, wire Report, rejected int) Attempt {
	_, problems := Inspect(policy, wire)
	problems = append(slices.Clone(wire.Form), problems...)
	// Ask for missing support while the author can still supply it.
	// On the last submission let the hub keep the verified items of
	// a mixed report. Never turn a missing quote into a verified fact.
	if policy.Own && policy.Layers && wire.Error == "" && rejected < MaxAttempts-1 {
		if l, ok := ParseLayers(wire.Artifacts); ok && l != nil {
			check := func(name string, items []Item) {
				for i, v := range items {
					if strings.TrimSpace(v.Quote) == "" {
						problems = append(problems, fmt.Sprintf("%s[%d]: приложи дословную quote из прочитанного сообщения. Без неё хаб не сохранит этот пункт. Если подтверждения нет, убери только этот пункт.", name, i))
					}
				}
			}
			check("temporal", l.Temporal)
			if len(l.CaseOutcomes()) == 0 {
				check("knowledge", l.Knowledge)
				check("state", l.State)
			}
		}
	}
	a := Attempt{Report: wire, Problems: problems}
	if len(problems) == 0 {
		return a
	}
	a.Remaining = max(0, MaxAttempts-rejected-1)
	if a.Remaining == 0 {
		if saved, ok := Salvage(policy, wire); ok {
			a.Report, a.Salvaged = saved, true
		}
		return a
	}
	// No copying facts, approvals or draft messages from a previous rejected
	// report. Tell the worker exactly what else it risks dropping on retry.
	if l, ok := ParseLayers(wire.Artifacts); ok && l != nil {
		var keep []string
		for _, group := range []struct {
			name string
			n    int
		}{
			{"state", len(l.State)}, {"knowledge", len(l.Knowledge)}, {"temporal", len(l.Temporal)},
			{"case", len(l.CaseOutcomes())}, {"action", len(l.Action)},
		} {
			if group.n > 0 {
				keep = append(keep, fmt.Sprintf("%s (%d)", group.name, group.n))
			}
		}
		if len(keep) > 0 {
			a.Problems = append(a.Problems, "Исправь указанные ошибки. Команда заменяет отчёт целиком. Сохрани остальные подтверждённые пункты в --layers: "+strings.Join(keep, ", ")+".")
		}
	}
	return a
}

// A conditional action needs a verified reason, even when reducing a broken
// card to text on the last retry. The hub checks the read itself.
func inspectDecision(p Policy, r Report) []string {
	if (p.ConditionRef == "" && !p.Investigation) || r.Error != "" {
		return nil
	}
	quiet := strings.EqualFold(strings.TrimSpace(r.Outcome), "quiet") || ImplicitQuiet(p, r)
	l, ok := ParseLayers(r.Artifacts)
	if !ok || l == nil || l.Review == nil || l.Review.Version != 14 {
		if quiet && !p.Investigation {
			return nil
		}
		return []string{"Добавь --layers.review с v=14, status, stopReason, card, notify и quote при подтверждении. Нет подтверждения — status=unknown и --outcome quiet."}
	}
	v := l.Review
	if quiet {
		return nil
	}
	var problems []string
	if p.ConditionRef != "" && v.SubjectRef != p.ConditionRef {
		problems = append(problems, "Укажи в review.subjectRef точный ключ события "+p.ConditionRef+" или --outcome quiet.")
	}
	if v.Status != "verified" || v.StopReason != "answered" || strings.TrimSpace(v.Quote) == "" || v.Card != "upsert" || v.Notify != "normal" {
		problems = append(problems, "Показ требует нового подтверждения из чтения. В review нужны status=verified, stopReason=answered, quote, card=upsert и notify=normal. Для неизвестного или снятого условия верни --outcome quiet без карточки.")
	}
	return problems
}
