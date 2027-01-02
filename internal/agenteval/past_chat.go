package agenteval

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/handoff"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// PastChat is a chat of Claude Code that stands on the machine when the agent of the run gets its words: one the person
// had before. The prompt names it as {{chat}} (its id) or {{chat link}} (the message the platform hands it over with
// when the next agent is to read it by itself, its last turn cut short by the limit).
type PastChat struct {
	Title string     `yaml:"title" json:"title"`
	Turns []PastTurn `yaml:"turns" json:"turns"`
}

// PastTurn is what the person said, what the agent did of it (WorkKB of steps nobody needs, so a chat is longer than one
// answer of read_conversation) and what it answered; no answer when the turn was cut short.
type PastTurn struct {
	Person string `yaml:"person" json:"person"`
	WorkKB int    `yaml:"work_kb" json:"workKb,omitempty"`
	Agent  string `yaml:"agent" json:"agent,omitempty"`
}

const (
	pastModel = "claude-opus-5-5"
	pastID    = "{{chat}}"
	pastLink  = "{{chat link}}"
	// maxPastWorkKB keeps the whole chat inside the window of the smallest model a scenario runs on.
	maxPastWorkKB = 200
)

func (p *PastChat) validate(prompts []Variant) error {
	if p == nil {
		for _, v := range prompts {
			if strings.Contains(v.Text, pastID) || strings.Contains(v.Text, pastLink) {
				return fmt.Errorf("prompt %s names a chat, but there is no setup.past_chat", v.ID)
			}
		}
		return nil
	}
	if p.Title == "" || len(p.Turns) == 0 {
		return errors.New("a past chat has a title and turns")
	}
	work := 0
	for i, t := range p.Turns {
		if t.Person == "" || t.WorkKB < 0 || (t.Agent == "" && i < len(p.Turns)-1) {
			return fmt.Errorf("turn %d of the past chat: the person's words, and the agent's answer in all but the last", i+1)
		}
		work += t.WorkKB
	}
	if work > maxPastWorkKB {
		return fmt.Errorf("the past chat has %d KB of work, at most %d", work, maxPastWorkKB)
	}
	return nil
}

// words puts the chat into the prompt.
func (p *PastChat) words(prompt, id string) string {
	link := handoff.Link(handoff.From{ID: id, Title: p.Title, Provider: wire.ProviderClaude, Model: pastModel, Cut: true})
	return strings.NewReplacer(pastLink, link, pastID, id).Replace(prompt)
}

// transcript is the chat as Claude Code keeps it.
func (p *PastChat) transcript(session, cwd string, start time.Time) []byte {
	var out bytes.Buffer
	parent, at, n := "", start, 0
	line := func(kind string, message map[string]any) {
		n++
		sum := sha256.Sum256(fmt.Appendf(nil, "%s %d", session, n))
		id := uuidOf(sum[:])
		at = at.Add(20 * time.Second)
		rec := map[string]any{"type": kind, "uuid": id, "parentUuid": nil, "isSidechain": false, "sessionId": session,
			"cwd": cwd, "version": "2.1.0", "userType": "external", "timestamp": at.UTC().Format("2006-01-02T15:04:05.000Z"), "message": message}
		if parent != "" {
			rec["parentUuid"] = parent
		}
		parent = id
		b, _ := json.Marshal(rec)
		out.Write(append(b, '\n'))
	}
	says := func(text, stop string) {
		line("assistant", map[string]any{"id": fmt.Sprintf("msg_past%04d", n), "type": "message", "role": "assistant", "model": pastModel,
			"content": []map[string]any{{"type": "text", "text": text}}, "stop_reason": stop, "usage": map[string]int{"input_tokens": 10, "output_tokens": 10}})
	}
	for i, t := range p.Turns {
		line("user", map[string]any{"role": "user", "content": t.Person})
		for kb := 0; kb < t.WorkKB; kb += 8 {
			says(pastWork(i+1, kb/8+1, min(8, t.WorkKB-kb)), "tool_use")
		}
		if t.Agent != "" {
			says(t.Agent, "end_turn")
		}
	}
	return out.Bytes()
}

// pastWork is a step of kb kilobytes that says nothing anybody needs.
func pastWork(turn, step, kb int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Step %d.%d, checked file by file:\n", turn, step)
	for i := 1; b.Len() < kb<<10; i++ {
		fmt.Fprintf(&b, "- module %d.%d.%d: read, nothing to change, its tests pass\n", turn, step, i)
	}
	return b.String()
}

func uuidOf(b []byte) string {
	h := hex.EncodeToString(b[:16])
	return h[:8] + "-" + h[8:12] + "-4" + h[13:16] + "-8" + h[17:20] + "-" + h[20:32]
}

// openPastChat puts the chat on the stand, as one the person continued from an earlier session, and says its id.
func (s *Stand) openPastChat(p *PastChat) (string, error) {
	sum := sha256.Sum256([]byte(s.name + p.Title))
	session := uuidOf(sum[:])
	s.past = filepath.Join(s.Home, ".claude", "projects", nonAlnum.ReplaceAllString(s.Work, "-"), session+".jsonl")
	if err := os.MkdirAll(filepath.Dir(s.past), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(s.past, p.transcript(session, s.Work, time.Now().Add(-2*time.Hour)), 0o600); err != nil {
		return "", err
	}
	cookie, err := s.pageSession()
	if err != nil {
		return "", err
	}
	var res struct {
		R    string `json:"r"`
		Code string `json:"code"`
		ID   string `json:"id"`
	}
	cmd := wire.ConversationResumeCmd{OpID: uuidOf(sum[16:]), Provider: wire.ProviderClaude, SessionID: session, Cwd: s.Work}
	if err := s.request(http.MethodPost, "/api/v2/cmd/"+string(wire.OpConversationResume), cmd, &res, cookie); err != nil {
		return "", err
	}
	if res.ID == "" {
		return "", fmt.Errorf("the runtime did not open the past chat: %s %s", res.R, res.Code)
	}
	return res.ID, nil
}
