package chatrole

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Antigravity's read step. Its CLI ends a run without a person at the first call its permission rules do not
// allow, so two things hold it: AntigravityAllow and AntigravityDeny, the rules, are the wall, and AnswerAntigravity, its
// PreToolUse hook, refuses in words what the wall would end the run for. The hook lets through no more than the wall.

// AntigravityHub is the name the run knows the read-only hub by.
const AntigravityHub = "harnessly-hub"

// AntigravityAllow and AntigravityDeny are its permission rules: harnessly's reads, the filters they are piped into and
// the read-only hub.
var (
	AntigravityAllow = []string{"command(harnessly issue)", "command(harnessly issues)", "command(harnessly page)",
		"command(harnessly pages)", "command(harnessly connections)", "command(harnessly connectors)",
		"command(harnessly dot chat-search)", "command(harnessly dot search)", "command(harnessly dot --help)",
		"command(harnessly dot case list)", "command(harnessly dot case get)",
		"command(harnessly dot case focus)", "command(harnessly dot case questions)", "command(harnessly dot case missed)",
		"command(harnessly --json connector read)", "command(harnessly --json dot search)", "command(harnessly --json dot chat-search)",
		"command(harnessly widget catalog)", "command(harnessly widget check)",
		"command(harnessly connector read)", "command(head)", "command(tail)", "command(wc)", "command(grep)",
		"mcp(" + AntigravityHub + "/*)"}
	AntigravityDeny = []string{"write_file(*)", "command(harnessly issue create)", "command(harnessly issue update)",
		"command(harnessly issue comment)", "command(harnessly page create)", "command(harnessly page update)"}
)

var (
	filterFlag = regexp.MustCompile(`^(-[a-zA-Z]?[0-9]*|[0-9]+)$`)
	grepFlag   = regexp.MustCompile(`^-[ivcnoEFwABC0-9]+$`)
)

// onWall tells a call of harnessly that AntigravityAllow lets go: a call past the hook that the rules refuse ends the run.
func onWall(words []string) bool {
	line := strings.Join(words, " ") + " "
	return slices.ContainsFunc(AntigravityAllow, func(rule string) bool {
		command, ok := strings.CutPrefix(rule, "command(")
		return ok && strings.HasPrefix(line, strings.TrimSuffix(command, ")")+" ")
	})
}

// antigravityStep is a step of a shell line Antigravity runs: a read of harnessly's, or a filter that names no file.
func antigravityStep(words []string) bool {
	if len(words) == 0 {
		return true
	}
	switch words[0] {
	case "harnessly":
		args, _, ok := productArgs(words[1:])
		return ok && productRead(args) && onWall(words)
	case "head", "tail", "wc":
		for _, w := range words[1:] {
			if !filterFlag.MatchString(w) || w == "-f" || w == "-F" {
				return false
			}
		}
		return true
	case "grep":
		patterns := 0
		for _, w := range words[1:] {
			if !grepFlag.MatchString(w) {
				patterns++
			}
		}
		return patterns == 1 && !strings.HasPrefix(words[len(words)-1], "-")
	}
	return false
}

// AnswerAntigravity is the hook's answer to one call of Antigravity's read step. What it cannot read it refuses.
func AnswerAntigravity(raw []byte, home string) []byte {
	var in struct {
		ToolCall struct {
			Name string `json:"name"`
			Args struct {
				CommandLine string
				Path        string
				ServerName  string
			} `json:"args"`
		} `json:"toolCall"`
	}
	ok := false
	if json.Unmarshal(raw, &in) == nil {
		switch args := in.ToolCall.Args; in.ToolCall.Name {
		case "run_command":
			ok = strings.TrimSpace(args.CommandLine) != "" && readLine(args.CommandLine, antigravityStep)
		case "call_mcp_tool":
			ok = args.ServerName == AntigravityHub
		case "read_file":
			// The CLI keeps the arguments of the servers' tools in files and reads them before a call.
			dir := filepath.Join(home, ".gemini", "antigravity-cli", "mcp", AntigravityHub) + string(filepath.Separator)
			ok = home != "" && strings.HasPrefix(filepath.Clean(args.Path), dir)
		}
	}
	answer := map[string]string{"decision": "allow"}
	if !ok {
		answer = map[string]string{"decision": "deny", "reason": "This run only reads: run `harnessly issue|issues|page|pages|connections|connectors|connector read …` " +
			"(a pipe into head, tail, wc or grep is fine) or call the tools of the MCP server " + AntigravityHub + ". Do not try another way: go on with what you know."}
	}
	out, _ := json.Marshal(answer)
	return out
}
