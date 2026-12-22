package design

import (
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// The rules of working on a board are read on demand: `design guide` prints the brief, the order of the
// work that every chat editing a design is told once, and `design guide <topic>` one topic.

// WorkGuideTopics are the topics of `design guide`, the brief first; slides is the brief of a presentation.
var WorkGuideTopics = []string{"brief", "format", "mobile", "settings", "check", "slides"}

// WorkGuide is a topic's text with the command's name put in; false when there is no such topic.
func WorkGuide(topic, cli string) (string, bool) {
	if !slices.Contains(WorkGuideTopics, topic) {
		return "", false
	}
	if topic == "format" {
		return New(Config{Texts: Texts{CLI: cli}}).text("format.md"), true
	}
	file := "texts/work/" + topic + ".md"
	if locale.Russian() {
		file = "texts/work/" + topic + ".ru.md"
	}
	raw, err := textFiles.ReadFile(file)
	if err != nil {
		panic(err)
	}
	return strings.ReplaceAll(string(raw), "{{cli}}", cli), true
}
