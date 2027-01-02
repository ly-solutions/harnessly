package realtime

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Gemini Live's BidiGenerateContent socket carries the whole session. The Google key stays on this machine.
// https://ai.google.dev/api/live
func geminiSetup(model, voice, mode, instructions string, noBarge bool) []byte {
	setup := map[string]any{
		"model": "models/" + model,
		"generationConfig": map[string]any{
			"responseModalities": []string{"AUDIO"},
			"speechConfig": map[string]any{"voiceConfig": map[string]any{
				"prebuiltVoiceConfig": map[string]string{"voiceName": voice},
			}},
		},
		"inputAudioTranscription":  struct{}{},
		"outputAudioTranscription": struct{}{},
		// Without compression audio-only sessions stop after 15 minutes, before maxCall.
		"contextWindowCompression": map[string]any{"slidingWindow": struct{}{}},
	}
	if noBarge {
		setup["realtimeInputConfig"] = map[string]string{"activityHandling": "NO_INTERRUPTION"}
	}
	if mode != ModeDigest {
		fn := handOverTool(mode, RouteGemini)
		setup["tools"] = []any{map[string]any{"functionDeclarations": []any{fn}}}
		instructions += "\n\nTo hand something over, call hand_over exactly once. You can keep talking while you wait for its result."
	}
	instructions += "\n\nMessages marked [Client note] are context from the workspace. Never hand them back as new requests."
	setup["systemInstruction"] = map[string]any{"parts": []any{map[string]string{"text": instructions}}}
	return frame(map[string]any{"setup": setup})
}

// Never send a vendor's response body, socket close reason or a failed handshake's headers to the page or journal.
func geminiError(status int, err error) *Error {
	reason := ""
	if err != nil {
		reason = strings.ToLower(err.Error())
	}
	switch {
	case status == http.StatusTooManyRequests || strings.Contains(reason, "resource_exhausted") ||
		strings.Contains(reason, "quota") || strings.Contains(reason, "rate limit"):
		return &Error{Code: CodeGeminiQuota, Status: http.StatusTooManyRequests, Detail: "Gemini Live quota exceeded"}
	case status == http.StatusUnauthorized || status == http.StatusForbidden ||
		strings.Contains(reason, "api key") || strings.Contains(reason, "api_key_invalid"):
		return &Error{Code: CodeGeminiKey, Status: http.StatusBadGateway, Detail: "Gemini Live key rejected"}
	}
	return &Error{Code: CodeGeminiFailed, Status: http.StatusBadGateway, Detail: "Gemini Live unavailable"}
}

type geminiMessage struct {
	SetupComplete *struct{}
	GoAway        *struct{}
	Error         *struct {
		Code    int
		Message string
	}
	ServerContent *struct {
		Interrupted, TurnComplete               bool
		InputTranscription, OutputTranscription struct {
			Text     string
			Finished bool
		}
		ModelTurn struct {
			Parts []struct {
				InlineData *struct {
					MimeType string
					Data     []byte
				}
			}
		}
	}
	ToolCall *struct {
		FunctionCalls []struct {
			ID, Name string
			Args     struct{ Task string }
		}
	}
}

// Google can send JSON as binary WebSocket messages. Only inlineData contains actual sound.
func readGemini(ctx context.Context, conn *websocket.Conn) (geminiMessage, *Error) {
	var m geminiMessage
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return m, geminiError(0, err)
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, geminiError(0, nil)
	}
	if m.GoAway != nil {
		// gemini-live-1 rejects transparent resumption. A previous handle can
		// predate speech or a handoff, so never reconnect or replay on drain.
		// https://aistudio.google.com/docs/live-api/session-management
		return geminiMessage{}, &Error{Code: CodeGeminiGoAway, Status: http.StatusServiceUnavailable,
			Detail: "Gemini Live завершает соединение. Звонок остановлен. Проверьте результат последней команды перед повтором."}
	}
	if m.Error != nil {
		return m, geminiError(m.Error.Code, errors.New(m.Error.Message))
	}
	return m, nil
}

func (s *Service) startGemini(ctx context.Context, key, mode, model, conv string, setup []byte, note func(string, string)) (*Started, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// A redirect must never carry the custom API key header to a second origin.
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	conn, resp, err := websocket.Dial(ctx, s.cfg.Endpoints.GeminiLive, &websocket.DialOptions{
		HTTPClient: client, HTTPHeader: http.Header{"X-Goog-Api-Key": {key}},
	})
	if err != nil {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		return nil, geminiError(status, err)
	}
	conn.SetReadLimit(4 << 20)
	if err := conn.Write(ctx, websocket.MessageText, setup); err != nil {
		_ = conn.CloseNow()
		return nil, geminiError(0, err)
	}
	first, failure := readGemini(ctx, conn)
	if failure != nil || first.SetupComplete == nil {
		_ = conn.CloseNow()
		if failure != nil {
			return nil, failure
		}
		return nil, geminiError(0, nil)
	}

	wire := &geminiWire{}
	c := &Call{id: newID(), mode: mode, route: RouteGemini, model: model, proto: wire, handoff: s.cfg.Handoff,
		started: time.Now(), wake: make(chan struct{}), conn: conn}
	c.relay = &relay{state: RelayConnected, note: note, start: c.started, pcm: func(samples []byte) {
		// JSON encodes the little-endian PCM bytes as base64.
		data := frame(map[string]any{"realtimeInput": map[string]any{
			"audio": map[string]any{"mimeType": "audio/pcm;rate=16000", "data": samples},
		}})
		if err := conn.Write(c.ctx, websocket.MessageText, data); err != nil {
			c.end("microphone disconnected")
		}
	}}
	s.keep(c, conv)
	go func() {
		defer s.forget(c)
		defer c.end("call ended")
		// The page may disappear between the POST and joining /audio.
		timer := time.AfterFunc(30*time.Second, func() {
			c.relay.joined.Do(func() { c.end("audio never joined") })
		})
		defer timer.Stop()
		for {
			m, failure := readGemini(c.ctx, conn)
			if failure != nil {
				if c.ctx.Err() == nil {
					event := Event{Type: "error", Message: failure.Code}
					if failure.Code == CodeGeminiGoAway {
						// Existing clients display unrecognized messages verbatim.
						event.Code, event.Message = failure.Code, failure.Detail
					}
					c.push(event)
				}
				return
			}
			wire.receive(c, m)
		}
	}()
	return &Started{ID: c.id, Route: RouteGemini, Model: model, Relay: true}, nil
}

type geminiWire struct {
	// The reader tracks streaming transcripts. The /say handler can answer a function concurrently.
	user, assistant strings.Builder
	tasks           sync.Map // function call ID → true until the first response, then false to ignore duplicates
}

func (g *geminiWire) receive(c *Call, m geminiMessage) {
	finish := func(role string, buf *strings.Builder) {
		if buf.Len() != 0 {
			c.push(Event{Type: "turn", Role: role, Text: buf.String()})
			buf.Reset()
		}
	}
	if sc := m.ServerContent; sc != nil {
		if sc.Interrupted {
			c.relay.sendPCM(nil)
			finish("assistant", &g.assistant)
		}
		if text := sc.InputTranscription.Text; text != "" {
			g.user.WriteString(text)
			c.push(Event{Type: "user", Text: text})
		}
		if sc.InputTranscription.Finished || sc.OutputTranscription.Text != "" || len(sc.ModelTurn.Parts) != 0 {
			finish("user", &g.user)
		}
		if !sc.Interrupted {
			for _, part := range sc.ModelTurn.Parts {
				audio := part.InlineData
				if audio != nil && strings.HasPrefix(audio.MimeType, "audio/pcm") && len(audio.Data) > 0 && len(audio.Data)%2 == 0 {
					c.relay.sendPCM(audio.Data)
				}
			}
			if text := sc.OutputTranscription.Text; text != "" {
				g.assistant.WriteString(text)
				c.push(Event{Type: "assistant", Text: text})
			}
		}
		if sc.TurnComplete {
			finish("user", &g.user)
			finish("assistant", &g.assistant)
		}
	}
	if m.ToolCall == nil || c.mode == ModeDigest {
		return
	}
	for _, fn := range m.ToolCall.FunctionCalls {
		task := strings.TrimSpace(fn.Args.Task)
		if fn.Name != handOver || task == "" || fn.ID == "" {
			continue
		}
		if _, seen := g.tasks.LoadOrStore(fn.ID, true); seen {
			continue
		}
		finish("user", &g.user)
		c.push(Event{Type: "task", ID: fn.ID, Text: task})
	}
}

func geminiText(text string, speak bool) [][]byte {
	return [][]byte{frame(map[string]any{"clientContent": map[string]any{
		"turns":        []any{map[string]any{"role": "user", "parts": []any{map[string]string{"text": text}}}},
		"turnComplete": speak,
	}})}
}

func (g *geminiWire) typed(text string) [][]byte { return geminiText(text, true) }

func (g *geminiWire) say(text, task string, speak bool) [][]byte {
	// A handoff may receive several updates (a permission question, then a result). Answer the tool exactly once.
	if task != "" && g.tasks.CompareAndSwap(task, true, false) {
		scheduling := "WHEN_IDLE"
		if !speak {
			scheduling = "SILENT"
		}
		return [][]byte{frame(map[string]any{"toolResponse": map[string]any{"functionResponses": []any{map[string]any{
			"id": task, "name": handOver, "scheduling": scheduling, "response": map[string]string{"result": text},
		}}}})}
	}
	return geminiText("[Client note] "+text, speak)
}
