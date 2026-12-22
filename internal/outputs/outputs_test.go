package outputs

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/delivery"
)

func TestHubDocsPublishIsAnArtifactCommand(t *testing.T) {
	for _, cmd := range []string{"harnessly docs publish plan.md", "cd /w && harnessly doc publish p.html --slug x", "artifacts publish --file a.md"} {
		if !artifactCmdRe.MatchString(cmd) {
			t.Errorf("not recognised: %s", cmd)
		}
	}
	if artifactCmdRe.MatchString("harnessly docs search publish") {
		t.Error("docs search is no publish")
	}
}

func TestArtifactMutationCannotClaimAnUnrelatedLink(t *testing.T) {
	cfg := Config{DocsHost: "docs.example.com"}
	const digest = "https://docs.example.com/a/digest"
	const notes = "https://docs.example.com/a/notes"
	for _, command := range []string{
		"harnessly docs publish notes.md --slug notes",
		"example-artifact list && example-artifact publish --file notes.md --slug notes",
	} {
		got := Of(cfg, Call{Tool: "Bash", Command: command}, []string{digest, notes})
		if len(got) != 1 || got[0].Ref != notes || got[0].Op != "changed" {
			t.Fatalf("%s: %+v", command, got)
		}
		if got := Of(cfg, Call{Tool: "Bash", Command: command}, []string{digest}); len(got) != 0 {
			t.Fatalf("unrelated link counted as an update: %+v", got)
		}
	}
	if got := Of(cfg, Call{Tool: "Bash", Command: "example-artifact list; example-artifact publish --file notes.md"}, []string{digest, notes}); len(got) != 0 {
		t.Fatalf("ambiguous links counted as publication: %+v", got)
	}
}

// One command may hand over several files: each has its card, a file handed over twice has one, as it was the last time.
func TestOneCommandHandsOverSeveralFiles(t *testing.T) {
	record := func(name, sum string) string {
		return delivery.Link(delivery.Info{Path: "/w/" + name, Name: name, Mime: "text/plain", Size: 1, SHA256: sum})
	}
	got := Of(Config{}, Call{Tool: "Bash", Command: "for f in *.txt; do harnessly deliver $f; done"},
		[]string{record("a.txt", "1"), record("b.txt", "2"), record("a.txt", "3")})
	if len(got) != 2 || got[0].Ref != "/w/a.txt" || got[0].SHA256 != "3" || got[1].Ref != "/w/b.txt" {
		t.Fatalf("%+v", got)
	}
}
