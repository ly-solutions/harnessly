package agentskills

import (
	"fmt"
	"strings"
)

// The ways a document is published on this machine (Options.Documents).
const (
	// DocumentsHub: `harnessly docs publish`, through the machine's hub.
	DocumentsHub = "hub"
	// DocumentsUnknown: the same command, on a machine whose hub did not say whether it keeps documents (an older one).
	DocumentsUnknown = "unknown"
	// DocumentsCatalog: `artifacts publish`, straight to the documents service; a machine without a hub.
	DocumentsCatalog = "catalog"
)

// edit is one passage of the harnessly skill put in this machine's words.
type edit struct{ from, to string }

// documentEdits put the workspace skill in line with the prompt's rule on documents: a text for the person is published
// and shown by its address, and a local .md is not the example of what to open. The pinned upstream tree stays as it is.
func documentEdits(via string) []edit {
	const opened = "harnessly open https://docs.example.com/a/release-plan-k3x9q2     # a document you published\n"
	const printed = "- Use the address exactly as the `artifacts` or `boards` command printed it."
	const section = "Make a diagram with the `boards` skill and publish a write-up with the `artifacts` skill; both print links. Then\n" +
		"`harnessly open` them. Every document you publish records this conversation, so the pane can list the\n" +
		"documents of the conversation.\n"
	const rule = "A text the person is to read (a report, a summary, an analysis, a plan, a specification) is a document, and a .md is only\n" +
		"its source: publish it with %s, `harnessly open` the address it prints and give that\n" +
		"address in the answer. Never finish with the path of a .md or by opening the local file. Repository files, drafts and\n" +
		"what the person wants kept local stay files. A team skill that names its own publishing command wins.%s\n\n" +
		"A diagram is made with the `boards` skill where it is installed; it prints a link to open too. Every document you\n" +
		"publish records this conversation, so the pane can list the documents of the conversation.\n"
	edits := []edit{
		{"harnessly open ./report.md                                        # a file\n",
			"harnessly open ./screenshot.png                                   # a file\n"},
		{"(for example \"write the result into `/home/me/work/review.md`\")",
			"(for example \"answer with the findings, the worst first\")"},
		{"`tab result` to read the screen, or read\n  the file you asked it to write.", "`tab result` to read the screen."},
	}
	said := ""
	switch via {
	case DocumentsHub, DocumentsUnknown:
		if via == DocumentsUnknown {
			said = " If the command says that no documents are kept here, give the text in your answer."
		}
		return append(edits,
			edit{opened, "harnessly open https://hub.example.com/agents/docs/release-plan-k3x9q2   # a document you published\n"},
			edit{printed, "- Use the address exactly as `harnessly docs publish` or the `boards` command printed it."},
			edit{section, fmt.Sprintf(rule, "`harnessly docs publish report.md --title \"…\"`", said)})
	case DocumentsCatalog:
		return append(edits,
			edit{section, fmt.Sprintf(rule, "`artifacts publish --file report.md --title \"…\"`",
				" Everyone who can sign in to the\ncatalog can read it: ask the person before you publish something sensitive.")})
	}
	return append(edits,
		edit{opened, ""},
		edit{printed, "- Use the address exactly as the command that made the thing printed it."},
		edit{section, "This workspace keeps no documents: give the person the text in your answer, or a file when they ask for one. A diagram is\n" +
			"made with the `boards` skill where it is installed; `harnessly open` the link it prints.\n"})
}

func withDocuments(via string, data []byte) []byte {
	text := string(data)
	for _, e := range documentEdits(via) {
		text = strings.Replace(text, e.from, e.to, 1)
	}
	return []byte(text)
}
