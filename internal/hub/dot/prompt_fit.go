package dot

import (
	"strings"

	"github.com/ly-solutions/harnessly/internal/jscompat"
)

const (
	// workerPromptCap is what a machine passes of a worker's prompt, in UTF-16 units; the rest is cut without a word
	// (agents.MaxInitialPrompt of runtimes before HRN-2109).
	workerPromptCap = 20_000
	// workerPromptReserve is kept for what is added before the rules: the step (withStage), the feed instructions, a
	// correction or a checkpoint (beforeRules).
	workerPromptReserve = 6_000
	// workerRulesAnchor starts the long rules, the only part of the prompt a cap may cut.
	workerRulesAnchor = "Подробные правила (событие и команда итога — выше):"
)

// beforeRules adds text after the event and before the long rules, or at the end of a prompt without them.
func beforeRules(prompt, text string) string {
	// The last one: an event's own text may hold the same words.
	if i := strings.LastIndex(prompt, workerRulesAnchor); i >= 0 {
		return prompt[:i] + strings.TrimLeft(text, "\n") + "\n" + prompt[i:]
	}
	return prompt + text
}

// clipContext keeps the whole lines of a context block that fit max UTF-16 units and says that the rest is left out.
func clipContext(block string, max int) string {
	const note = "(Часть контекста не поместилась: если нужна, прочитай дела командой harnessly dot case list.)"
	room := max - jscompat.Len(note) - 1
	var sb strings.Builder
	for _, line := range strings.SplitAfter(block, "\n") {
		if room -= jscompat.Len(line); room < 0 {
			break
		}
		sb.WriteString(line)
	}
	return strings.TrimRight(sb.String(), "\n") + "\n" + note
}
