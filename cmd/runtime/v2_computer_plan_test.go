package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/convo"
	"github.com/ly-solutions/harnessly/internal/wire"
)

var planPNG = base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nfake"))

func planBody(t *testing.T, messages ...map[string]any) []byte {
	t.Helper()
	if len(messages) == 0 {
		messages = []map[string]any{{"role": "user", "content": []map[string]any{
			{"type": "text", "text": "the screen"}, {"type": "image", "mediaType": "image/png", "data": planPNG}}}}
	}
	raw, err := json.Marshal(map[string]any{"system": "You plan clicks.", "messages": messages, "maxTokens": 1024})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestComputerPlanRequestIsChecked(t *testing.T) {
	req, msg := parsePlanRequest(planBody(t))
	if msg != "" || req.System != "You plan clicks." || req.MaxTokens != 1024 || len(req.Messages) != 1 {
		t.Fatalf("a good body: %q %+v", msg, req)
	}
	if img := req.Messages[0].Blocks[1]; img.Type != "image" || img.MediaType != "image/png" || !bytes.HasPrefix(img.Data, []byte("\x89PNG")) {
		t.Fatalf("the picture is decoded: %+v", img)
	}
	user := func(content ...map[string]any) map[string]any {
		return map[string]any{"role": "user", "content": content}
	}
	for name, body := range map[string][]byte{
		"not json":      []byte("{"),
		"no system":     []byte(`{"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}]}`),
		"no messages":   []byte(`{"system":"s","messages":[]}`),
		"bad role":      planBody(t, map[string]any{"role": "system", "content": []map[string]any{{"type": "text", "text": "x"}}}),
		"bad block":     planBody(t, user(map[string]any{"type": "audio"})),
		"gif":           planBody(t, user(map[string]any{"type": "image", "mediaType": "image/gif", "data": planPNG})),
		"bad base64":    planBody(t, user(map[string]any{"type": "image", "mediaType": "image/png", "data": "!!"})),
		"ends with ai":  planBody(t, user(map[string]any{"type": "text", "text": "x"}), map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "y"}}}),
		"assistant img": planBody(t, map[string]any{"role": "assistant", "content": []map[string]any{{"type": "image", "mediaType": "image/png", "data": planPNG}}}, user(map[string]any{"type": "text", "text": "x"})),
		"bad maxTokens": []byte(`{"system":"s","maxTokens":0,"messages":[{"role":"user","content":[{"type":"text","text":"x"}]}]}`),
	} {
		if _, msg := parsePlanRequest(body); msg == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestComputerPlanProviderFollowsTheChat(t *testing.T) {
	t.Setenv("RUNTIME_COMPUTER_PLAN_MODEL", "")
	c, refusal := planCallFor(wire.Conversation{Provider: wire.ProviderClaude, Model: &wire.Model{ID: "opus"}})
	if refusal != nil || c.Provider != wire.ProviderClaude || c.Model != "sonnet" || c.Profile != "" {
		t.Fatalf("claude: %+v %v", c, refusal)
	}
	c, refusal = planCallFor(wire.Conversation{Provider: wire.ProviderClaude, Model: &wire.Model{ID: "zai/glm-5", Profile: "glm"}})
	if refusal != nil || c.Model != "zai/glm-5" || c.Profile != "glm" {
		t.Fatalf("claude on a profile keeps the chat's model: %+v %v", c, refusal)
	}
	c, refusal = planCallFor(wire.Conversation{Provider: wire.ProviderCodex, Model: &wire.Model{ID: "gpt-5.5", Profile: "codex-login-2"}})
	if refusal != nil || c.Model != "gpt-5.5" || c.Profile != "codex-login-2" {
		t.Fatalf("codex: %+v %v", c, refusal)
	}
	if c, refusal = planCallFor(wire.Conversation{Provider: wire.ProviderAntigravity}); refusal != nil || c.Provider != wire.ProviderAntigravity {
		t.Fatalf("antigravity: %+v %v", c, refusal)
	}
	if _, refusal = planCallFor(wire.Conversation{Provider: "gemini"}); refusal == nil || refusal.code != planUnsupported {
		t.Fatalf("another provider: %v", refusal)
	}
}

func TestComputerPlanNDJSON(t *testing.T) {
	w := httptest.NewRecorder()
	out := &ndjsonOut{w: w}
	out.delta("click 412 230\n")
	out.delta("")
	out.delta(`type "hello"` + "\n")
	out.done()
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/x-ndjson" || !w.Flushed {
		t.Fatalf("status %d %q flushed %v", w.Code, w.Header().Get("Content-Type"), w.Flushed)
	}
	want := `{"text":"click 412 230\n","type":"delta"}` + "\n" + `{"text":"type \"hello\"\n","type":"delta"}` + "\n" + `{"type":"done"}` + "\n"
	if w.Body.String() != want {
		t.Fatalf("lines:\n%s", w.Body.String())
	}

	w = httptest.NewRecorder()
	(&ndjsonOut{w: w}).fail(&planError{code: planQuota, message: "limit"})
	var refusal map[string]string
	if w.Code != http.StatusTooManyRequests || json.Unmarshal(w.Body.Bytes(), &refusal) != nil || refusal["code"] != "quota" || refusal["error"] != "limit" {
		t.Fatalf("before the first line: %d %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	out = &ndjsonOut{w: w}
	out.delta("click")
	out.fail(&planError{code: planFailed, message: "broke"})
	if lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n"); w.Code != http.StatusOK || len(lines) != 2 ||
		lines[1] != `{"code":"failed","message":"broke","type":"error"}` {
		t.Fatalf("mid-stream: %d %q", w.Code, w.Body.String())
	}
}

func TestComputerPlanServe(t *testing.T) {
	chats := map[string]wire.Conversation{
		"tab-claude": {ID: "tab-claude", Provider: wire.ProviderClaude},
		"tab-other":  {ID: "tab-other", Provider: "gemini"},
	}
	release := make(chan struct{})
	started := make(chan planCall, 1)
	p := &v2ComputerPlan{record: func(id string) (wire.Conversation, bool) { c, ok := chats[id]; return c, ok },
		run: func(ctx context.Context, c planCall, onDelta func(string)) error {
			started <- c
			if st, err := os.Stat(c.Dir); err != nil || !st.IsDir() {
				t.Errorf("no empty folder: %v", err)
			}
			onDelta("click 1 2\n")
			<-release
			return nil
		}}
	post := func(conv string, body []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/v2/conversations/"+conv+"/computer/plan", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		if err := p.Serve(w, r, conv); err != nil {
			if errors.Is(err, convo.ErrNotFound) {
				w.Code = http.StatusNotFound
				return w
			}
			t.Fatal(err)
		}
		return w
	}
	if w := post("tab-none", planBody(t)); w.Code != http.StatusNotFound {
		t.Fatalf("unknown chat: %d", w.Code)
	}
	if w := post("tab-other", planBody(t)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"unsupported"`) {
		t.Fatalf("other provider: %d %s", w.Code, w.Body.String())
	}
	if w := post("tab-claude", []byte(`{}`)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"bad_request"`) {
		t.Fatalf("bad body: %d %s", w.Code, w.Body.String())
	}
	first := make(chan *httptest.ResponseRecorder)
	go func() { first <- post("tab-claude", planBody(t)) }()
	var got planCall
	select {
	case got = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("plan did not start")
	}
	if w := post("tab-claude", planBody(t)); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"busy"`) {
		t.Fatalf("a second step at once: %d %s", w.Code, w.Body.String())
	}
	close(release)
	w := <-first
	if w.Code != http.StatusOK || w.Body.String() != `{"text":"click 1 2\n","type":"delta"}`+"\n"+`{"type":"done"}`+"\n" {
		t.Fatalf("stream: %d %q", w.Code, w.Body.String())
	}
	if _, err := os.Stat(got.Dir); !os.IsNotExist(err) {
		t.Fatalf("the folder stays: %v", err)
	}
	if got.Provider != wire.ProviderClaude || len(got.Req.Messages) != 1 {
		t.Fatalf("call: %+v", got)
	}
}

func TestComputerPlanClaudeStreamToDeltas(t *testing.T) {
	var deltas []string
	st := &claudePlanStream{}
	for _, l := range []string{
		`{"type":"system","subtype":"init"}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"click "}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"hm"}}}`,
		`{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"412 230\n"}}}`,
		`{"type":"assistant","message":{"content":[{"type":"text","text":"click 412 230\n"}]}}`,
		`not json`,
		`{"type":"result","is_error":false,"result":"click 412 230\n"}`,
	} {
		st.line([]byte(l), func(s string) { deltas = append(deltas, s) })
	}
	if !slices.Equal(deltas, []string{"click ", "412 230\n"}) || st.result == nil || st.result.isError {
		t.Fatalf("deltas %q result %+v", deltas, st.result)
	}
	// Without partial messages the whole text of the message goes once.
	deltas, st = nil, &claudePlanStream{}
	st.line([]byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"done"}]}}`), func(s string) { deltas = append(deltas, s) })
	if !slices.Equal(deltas, []string{"done"}) {
		t.Fatalf("whole message: %q", deltas)
	}
}

func TestComputerPlanCodexStreamToDeltas(t *testing.T) {
	var deltas []string
	st := &codexPlanStream{}
	for _, l := range []string{
		`{"type":"thread.started","thread_id":"x"}`,
		`{"type":"error","message":"429 retrying"}`,
		`{"type":"item.updated","item":{"id":"item_0","type":"agent_message","text":"click"}}`,
		`{"type":"item.completed","item":{"id":"item_0","type":"agent_message","text":"click 4 5"}}`,
		`{"type":"item.completed","item":{"id":"item_1","type":"reasoning","text":"secret"}}`,
		`{"type":"turn.completed"}`,
	} {
		st.line([]byte(l), func(s string) { deltas = append(deltas, s) })
	}
	if !slices.Equal(deltas, []string{"click", " 4 5"}) || st.failure != "" {
		t.Fatalf("deltas %q failure %q", deltas, st.failure)
	}
	st.line([]byte(`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}`), func(string) {})
	if e := planCLIError("Codex", st.failure); e.code != planQuota {
		t.Fatalf("limit: %+v", e)
	}
}

func TestComputerPlanCLIErrors(t *testing.T) {
	for said, code := range map[string]string{
		"Claude AI usage limit reached|1797719400":                       planQuota,
		"You've hit your limit · resets 5pm":                             planQuota,
		"Invalid API key · Please run /login":                            planUnavailable,
		"This model does not support image input":                        planUnsupported,
		"\n⚠ Individual quota reached. Please upgrade your subscription": planQuota,
		"something odd": planFailed,
		"":              planFailed,
	} {
		if e := planCLIError("Claude", said); e.code != code {
			t.Errorf("%q: %s", said, e.code)
		}
	}
	if !agyLimitRe.MatchString("\n⚠ Individual quota reached. Resets in 11h.\n") || agyLimitRe.MatchString("click 4 5 to raise the limit") {
		t.Fatal("Antigravity's notice of a limit is told from an answer")
	}
}

// A fake Claude Code gets the step the way the real one does: the arguments that take every tool, MCP server, hook and
// saved session away, the system prompt in a file, and the picture as a base64 block on stdin.
func TestComputerPlanClaudeCLI(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	seen := filepath.Join(dir, "seen")
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + seen + ".args\ncat > " + seen + ".stdin\n" +
		"while [ $# -gt 0 ]; do if [ \"$1\" = --system-prompt-file ]; then cp \"$2\" " + seen + ".system; fi; shift; done\n" +
		`echo '{"type":"stream_event","event":{"type":"content_block_delta","delta":{"type":"text_delta","text":"click 7 8"}}}'` + "\n" +
		`echo '{"type":"result","is_error":false,"result":"click 7 8"}'` + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "runtime.json")
	if err := os.WriteFile(cfg, []byte(`{"claude_binary":"`+bin+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	req, msg := parsePlanRequest(planBody(t, map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": "goal"}}},
		map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "click 1 1"}}},
		map[string]any{"role": "user", "content": []map[string]any{{"type": "image", "mediaType": "image/png", "data": planPNG}}}))
	if msg != "" {
		t.Fatal(msg)
	}
	p := &v2ComputerPlan{runtimeFile: cfg}
	var deltas []string
	work := t.TempDir()
	err := p.ask(t.Context(), planCall{Provider: wire.ProviderClaude, Model: "sonnet", Dir: work, Req: req}, func(s string) { deltas = append(deltas, s) })
	if err != nil || !slices.Equal(deltas, []string{"click 7 8"}) {
		t.Fatalf("err %v deltas %q", err, deltas)
	}
	args, _ := os.ReadFile(seen + ".args")
	want := strings.Join(claudePlanArgs("sonnet", filepath.Join(work, "system.txt"), `{"disableAllHooks":true}`), "\n") + "\n"
	if string(args) != want {
		t.Fatalf("args:\n%s", args)
	}
	for _, flag := range []string{"--tools\n\n", "--strict-mcp-config", "--no-session-persistence", "--input-format\nstream-json", "--include-partial-messages"} {
		if !strings.Contains(string(args), flag) {
			t.Fatalf("no %q in args", flag)
		}
	}
	if system, _ := os.ReadFile(seen + ".system"); string(system) != "You plan clicks." {
		t.Fatalf("system: %q", system)
	}
	var in struct {
		Type    string `json:"type"`
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type, MediaType, Data string
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	stdin, _ := os.ReadFile(seen + ".stdin")
	if err := json.Unmarshal(stdin, &in); err != nil || in.Type != "user" || len(in.Message.Content) != 3 {
		t.Fatalf("stdin: %v %s", err, stdin)
	}
	c := in.Message.Content
	if c[0].Text != "goal" || c[1].Text != earlierReply+"click 1 1" || c[2].Type != "image" || c[2].Source.Data != planPNG {
		t.Fatalf("content: %+v", c)
	}
}

func TestComputerPlanCodexArgs(t *testing.T) {
	req, _ := parsePlanRequest(planBody(t))
	dir := t.TempDir()
	prompt, images, err := codexPlanInput(req, dir)
	if err != nil || len(images) != 1 || filepath.Dir(images[0]) != dir || !strings.Contains(prompt, "[attached image 1]") ||
		!strings.HasPrefix(prompt, "<system>\nYou plan clicks.") {
		t.Fatalf("input: %v %q %q", err, images, prompt)
	}
	args := codexPlanArgs("gpt-5.5", []string{"-c", `model_provider="x"`}, images)
	for _, want := range []string{"exec", "--json", "--ephemeral", "--ignore-user-config", "read-only", "-m", "gpt-5.5", "--image=" + images[0], `model_provider="x"`} {
		if !slices.Contains(args, want) {
			t.Fatalf("no %q in %q", want, args)
		}
	}
	if args[len(args)-1] != "-" {
		t.Fatalf("the prompt is read from stdin: %q", args)
	}
}
