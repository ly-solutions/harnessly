package layoutapi

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/apptask"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// A routine that continues a chat (docs/hub/routines.md) runs in the chat it was made in: the hub's prompt is
// put into that chat's line (convo.DeliverRoutine), not into a new chat. The chat's agent was started long before the
// run, so the run's token cannot reach it in its environment: it is written to a file of its own (0600) that the
// prompt sources, and the prompt names the file by hubproto.RunEnvMark, which is replaced here by its path. The token never
// enters the text, so never the transcript.

// runEnvKept is how long a run's environment file stays: past the hub's two hours for a report and a margin.
const runEnvKept = 48 * time.Hour

var (
	routineRunID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	envKey       = regexp.MustCompile(`^[A-Z_][A-Z0-9_]{0,63}$`)
)

// POST <platform>/automations/send {conversationId, runId, prompt, env, from}: a routine's run into the chat it
// continues. 202 {conversationId, mode: "queued"}; 404 chat-gone when the chat is no more; 409 agent-gone when its
// agent cannot be resumed.
func (a *api) automationSend(c *call) {
	if !a.machineAgentPost(c) {
		return
	}
	if a.l.Continue == nil || a.l.RunEnvDir == "" {
		c.fail(503, "this runtime does not continue chats")
		return
	}
	conv, _ := c.str("conversationId")
	runID, _ := c.str("runId")
	prompt, _ := c.str("prompt")
	conv = strings.TrimSpace(conv)
	if conv == "" || len(conv) > 200 || !routineRunID.MatchString(runID) || strings.TrimSpace(prompt) == "" {
		c.fail(400, "conversationId, runId and prompt are needed")
		return
	}
	env := map[string]string{}
	if v, _ := c.field("env"); v != nil {
		o, ok := v.(*jsvalue.Object)
		if !ok {
			c.fail(400, "env is an object of strings")
			return
		}
		for _, k := range o.Keys() {
			val, _ := o.Get(k)
			s, isStr := val.(string)
			if !isStr || !envKey.MatchString(k) || strings.ContainsAny(s, "\x00\n\r") {
				c.fail(400, "env is an object of strings")
				return
			}
			env[k] = s
		}
	}
	if strings.Contains(prompt, hubproto.RunEnvMark) {
		path, err := writeRunEnv(a.l.RunEnvDir, runID, env, time.Now())
		if err != nil {
			c.fail(500, "the run's environment was not written: "+err.Error())
			return
		}
		prompt = strings.ReplaceAll(prompt, hubproto.RunEnvMark, path)
	}
	label := locale.Pick("Routine", "Регулярная задача")
	if from := appFrom(c); from != nil && from.Title != "" {
		label += " · " + from.Title
	}
	text := apptask.Wrap(&wire.ChatFrom{App: "routines", Label: label}, prompt)
	res := a.l.Continue(c.r.Context(), conv, runID, text)
	if res.R != wire.ResultRefused {
		c.reply(202, jsvalue.NewObject("conversationId", conv, "mode", "queued"))
		return
	}
	switch res.Code {
	case wire.RefuseNotFound:
		c.fail(404, hubproto.SendChatGone)
	case wire.RefuseAgentGone:
		c.fail(409, hubproto.SendAgentGone)
	default:
		c.fail(503, "the chat did not take the run: "+string(res.Code))
	}
}

// writeRunEnv writes the run's variables as a shell file only its owner reads, and drops the files of runs long over.
func writeRunEnv(dir, runID string, env map[string]string, now time.Time) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if old, err := os.ReadDir(dir); err == nil {
		for _, e := range old {
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > runEnvKept {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
	keys := slices.Sorted(maps.Keys(env))
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "export %s='%s'\n", k, strings.ReplaceAll(env[k], "'", `'\''`))
	}
	path := filepath.Join(dir, runID+".env")
	tmp, err := os.CreateTemp(dir, ".run-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(b.String()); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	return path, os.Rename(tmp.Name(), path)
}
