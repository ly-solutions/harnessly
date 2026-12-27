package prompts

import (
	"encoding/json"
	"time"

	"github.com/ly-solutions/harnessly/internal/screen"
)

// The operations behind the routes: each takes the request body (JSON) or query value and answers a Response. The HTTP
// layer checks the session cookie (403), the method (405, with Allow), the JSON content type where a route needs it
// (415) and Cache-Control, then writes the Response.

// Response is a route's answer: the status and the JSON body (nil: no body).
type Response struct {
	Status int
	Body   any
}

// ErrorBody is a refusal; Code carries the command runner's error on switch-model and names a queue refusal
// (CodeNotQueued), Waits says the agent reads the message at its next step by itself.
type ErrorBody struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
	Waits bool   `json:"waits,omitempty"`
}

func fail(status int, message string) Response { return Response{status, ErrorBody{Error: message}} }

func ok(body any) Response { return Response{200, body} }

// fields is a request body as an object; anything else reads as an empty one.
type fields map[string]json.RawMessage

func decodeFields(body []byte) fields {
	var f fields
	if json.Unmarshal(body, &f) != nil || f == nil {
		return fields{}
	}
	return f
}

// str is the field when it is a JSON string.
func (f fields) str(key string) (string, bool) {
	raw, present := f[key]
	if !present {
		return "", false
	}
	return jsonString(raw)
}

func (f fields) text(key string) string { s, _ := f.str(key); return s }

// --- POST /switch-model -------------------------------------------------------------------------------------------

// SwitchModelBody is the frozen 200 answer of switch-model.
type SwitchModelBody struct {
	OK bool `json:"ok"`
	// Confirmed: Claude asked "Switch model?" and the web accepted it.
	Confirmed bool `json:"confirmed"`
}

// SwitchModel is `{session, model}` (a frozen contract): /model <model> through the command runner. 200, or 400 | 404 |
// 409 with {error} (and the runner's code); a menu the command left open is handed to the page as needs-input.
func (s *Service) SwitchModel(body []byte) Response {
	f := decodeFields(body)
	session, model := f.text("session"), f.text("model")
	if session == "" || !ModelIDRE.MatchString(model) {
		return fail(400, msgUnknownModel.String())
	}
	r := s.RunCommand(RunInput{Session: session, Provider: ProviderClaude, Line: "/model " + model, ExpectModel: true})
	if r.Status != 200 {
		status := r.Status
		if status == 422 || status == 500 {
			status = 409
		}
		e, _ := r.Body.(*RunError)
		if e == nil {
			e = &RunError{}
		}
		return Response{status, ErrorBody{Error: e.Message, Code: e.Error}}
	}
	b, _ := r.Body.(*RunBody)
	if b != nil && b.Outcome == "menu" {
		tab, known := s.cfg.Tabs.TabOfSession(session)
		if known && s.MarkNeedsInputFromScreen(tab.ID) {
			return fail(409, msgMenu.String())
		}
		return fail(409, msgMenuInTerminal.String())
	}
	return ok(SwitchModelBody{OK: true, Confirmed: b != nil && b.Outcome == "confirmed" && b.Asked != nil && *b.Asked})
}

const (
	chatAboutStep  = 120 * time.Millisecond
	chatAboutMoves = 16
)

// chatAboutQuestion closes Claude's AskUserQuestion dialog by its «Chat about this» row: the cursor is moved down
// until it stands on that row, read off the screen after every key (the row's place differs with previews, a free-text
// row and several options), then Enter; a dialog without the row is closed by Esc. True once the dialog has left the screen.
func (s *Service) chatAboutQuestion(session string) bool {
	for moves := 0; ; moves++ {
		plain, ok := s.cfg.Panes.Capture(session)
		if !ok {
			return false
		}
		key, last := screen.LeaveQuestionKey(plain)
		if key == "" || (!last && moves >= chatAboutMoves) || s.cfg.Panes.SendRawKeys(session, key) != nil {
			return false
		}
		if last {
			break
		}
		s.clock.Sleep(chatAboutStep)
	}
	read := func() (string, bool) { return s.cfg.Panes.Capture(session) }
	return screen.WaitForQuestionGone(read, s.clock.Sleep)
}
