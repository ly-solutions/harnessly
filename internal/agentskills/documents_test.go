package agentskills

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/skills"
)

// Every passage is still in the pinned skill: an update of it that words one differently must not bring «open ./report.md»
// back unnoticed.
func TestTheSkillFollowsTheRuleOnDocuments(t *testing.T) {
	raw, err := fs.ReadFile(skills.Upstream, "upstream/agent-skills/plugins/harnessly/skills/harnessly/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for via, want := range map[string][]string{
		DocumentsHub:     {"harnessly docs publish report.md", "agents/docs/release-plan"},
		DocumentsUnknown: {"harnessly docs publish report.md", "If the command says that no documents are kept here"},
		DocumentsCatalog: {"artifacts publish --file report.md", "/a/release-plan", "ask the person before you publish something sensitive"},
		"":               {"keeps no documents"},
	} {
		for _, e := range documentEdits(via) {
			if strings.Count(string(raw), e.from) != 1 {
				t.Errorf("%q: the skill has no such passage: %q", via, e.from)
			}
		}
		text := string(withDocuments(via, raw))
		for _, w := range want {
			if !strings.Contains(text, w) {
				t.Errorf("%q: no %q", via, w)
			}
		}
		for _, bad := range []string{"open ./report.md", "review.md", "%s", "%!"} {
			if strings.Contains(text, bad) {
				t.Errorf("%q: still %q", via, bad)
			}
		}
		if via != "" && strings.Contains(text, "keeps no documents") {
			t.Errorf("%q: told that there are no documents", via)
		}
		if via == "" && (strings.Contains(text, "docs publish") || strings.Contains(text, "`artifacts`") || strings.Contains(text, "a document you published")) {
			t.Error("a workspace without documents is told to publish")
		}
	}
}
