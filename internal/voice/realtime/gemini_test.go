package realtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestGeminiRequiresExplicitChoiceAndNeverFallsBack(t *testing.T) {
	key := "test-google-credential"
	s := New(Config{
		Dir: t.TempDir(), SubscriptionOn: true,
		Tokens:    TokenFunc(func() (Token, bool) { return Token{Access: "signed-in"}, true }),
		Key:       func() (string, bool) { return "openai-credential", true },
		GeminiKey: func() (string, bool) { return key, key != "" },
	})
	save := func(st Settings) {
		t.Helper()
		if err := s.SaveSettings(st); err != nil {
			t.Fatal(err)
		}
	}
	save(Settings{Subscription: true, Voice: "maple"})
	if st := s.State(); st.Route != RouteSubscription || !st.HasGeminiKey || !st.HasKey {
		t.Fatal(st)
	}
	save(Settings{Provider: RouteGemini, Voice: "maple", Model: Model})
	if st := s.State(); !st.Ready || st.Subscription || st.Route != RouteGemini || st.Voice != "Kore" ||
		st.Model != "gemini-live-1" || len(st.Models) != 1 || bytes.Contains(frame(st), []byte(key)) {
		t.Fatal("wrong Gemini state")
	}
	for _, in := range []CallInput{{Provider: RouteSubscription}, {Relay: true}, {Provider: RouteGemini, SDP: "v=0"}} {
		_, err := s.Start(t.Context(), in)
		if e, ok := ErrorOf(err); !ok || e.Code != CodeProviderChanged && e.Code != CodeBadRequest {
			t.Fatalf("stale or incompatible page: %v", err)
		}
	}
	save(Settings{Provider: RouteGemini, Voice: "Puck"})
	save(Settings{Provider: RouteSubscription, Voice: "Puck"})
	if st := s.State(); !st.Subscription || st.Voice != "maple" || st.Route != RouteSubscription {
		t.Fatal(st)
	}
	key = ""
	save(Settings{Provider: RouteGemini, Voice: "maple"})
	if st := s.State(); st.Ready || st.Route != "" || st.Provider != RouteGemini || st.Voice != "Puck" {
		t.Fatal(st)
	}
	_, err := s.Start(t.Context(), CallInput{Relay: true, Provider: RouteGemini})
	if e, ok := ErrorOf(err); !ok || e.Code != CodeGeminiKey {
		t.Fatalf("missing key: %v", err)
	}
	if err := s.SaveSettings(Settings{Provider: "unrecognized"}); err == nil {
		t.Fatal("unknown provider accepted")
	}
	if route(Settings{Provider: RouteSubscription, Subscription: true}, false, true, true) != "" ||
		route(Settings{Subscription: true}, false, true, true) != RouteKey ||
		route(Settings{}, false, false, true) != "" {
		t.Fatal("explicit providers must never silently change destinations, legacy settings retain the OpenAI fallback")
	}
}

func TestGeminiCallOverMachine(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const key = "google-test-credential"
	serverConn := make(chan *websocket.Conn, 1)
	setup := make(chan string, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Goog-Api-Key") != key || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "" {
			http.Error(w, "bad header", http.StatusUnauthorized)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_, raw, err := ws.Read(ctx)
		if err != nil {
			_ = ws.CloseNow()
			return
		}
		setup <- string(raw)
		_ = ws.Write(ctx, websocket.MessageBinary, []byte(`{"setupComplete":{}}`))
		serverConn <- ws
	}))
	defer upstream.Close()
	guard := make(chan bool, 2)
	handoffs := make(chan string, 3)
	s := New(Config{
		Dir: t.TempDir(), GeminiKey: func() (string, bool) { return key, true },
		Endpoints: Endpoints{GeminiLive: "ws" + strings.TrimPrefix(upstream.URL, "http")},
		Live: func(conv string, on bool) {
			if conv == "current-chat" {
				guard <- on
			}
		},
		Handoff: func(step, mode, id, text string) { handoffs <- step + "/" + mode + "/" + id + "/" + text },
		Notes:   func(string) []string { return []string{"remembered-preference"} },
	})
	if err := s.SaveSettings(Settings{Provider: RouteGemini, Voice: "Kore", NoBarge: true}); err != nil {
		t.Fatal(err)
	}
	st, err := s.Start(ctx, CallInput{Mode: ModeAgent, Conv: "current-chat", Provider: RouteGemini, Relay: true, Screen: "test-screen"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Hang(st.ID)
	vendor := <-serverConn
	defer vendor.CloseNow()
	if !st.Relay || st.Route != RouteGemini || st.SDP != "" || st.Model != "gemini-live-1" || len(guard) != 1 || !<-guard {
		t.Fatal(st)
	}
	body := <-setup
	for _, part := range []string{`"model":"models/gemini-live-1"`, `"voiceName":"Kore"`, `"responseModalities":["AUDIO"]`,
		`"inputAudioTranscription":{}`, `"outputAudioTranscription":{}`, `"name":"hand_over"`, `"behavior":"NON_BLOCKING"`,
		`"activityHandling":"NO_INTERRUPTION"`, "remembered-preference", "test-screen"} {
		if !strings.Contains(body, part) || strings.Contains(body, key) {
			t.Fatalf("bad setup, expected %q and no credentials", part)
		}
	}
	c, err := s.Call(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	if events, _, _ := c.Events(0); len(events) > 0 {
		t.Fatal("greeting would be lost before the page joins")
	}
	pageServer := httptest.NewServer(s.Handler("/live", func(http.ResponseWriter, *http.Request) bool { return true }))
	defer pageServer.Close()
	page, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(pageServer.URL, "http")+"/live/calls/"+st.ID+"/audio", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer page.CloseNow()
	read := func(ws *websocket.Conn, kind websocket.MessageType) string {
		t.Helper()
		got, data, err := ws.Read(ctx)
		if err != nil || got != kind {
			t.Fatalf("reading frame %v: %v", got, err)
		}
		return string(data)
	}
	write := func(ws *websocket.Conn, kind websocket.MessageType, data string) {
		t.Helper()
		if err := ws.Write(ctx, kind, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if read(page, websocket.MessageText) != string(stateFrame(RelayConnected)) {
		t.Fatal("audio socket did not connect")
	}
	write(page, websocket.MessageText, `{"setup":{"model":"untrusted"}}`)
	write(page, websocket.MessageBinary, "\x01")
	write(page, websocket.MessageBinary, "\x01\x02\x03\x04")
	if mic := read(vendor, websocket.MessageText); !strings.Contains(mic, `"data":"AQIDBA=="`) ||
		!strings.Contains(mic, `"mimeType":"audio/pcm;rate=16000"`) || !strings.Contains(mic, `"realtimeInput"`) {
		t.Fatalf("microphone: %s", mic)
	}
	write(vendor, websocket.MessageBinary, `{"serverContent":{"inputTranscription":{"text":"Открой "}}}`)
	write(vendor, websocket.MessageText, `{"serverContent":{"inputTranscription":{"text":"файл"}}}`)
	const tool = `{"toolCall":{"functionCalls":[{"name":"hand_over","id":"call_1","args":{"task":"Открой файл"}}]}}`
	write(vendor, websocket.MessageText, tool)
	write(vendor, websocket.MessageText, tool)
	write(vendor, websocket.MessageBinary, `{"serverContent":{"modelTurn":{"parts":[{"inlineData":{"mimeType":"audio/pcm;rate=24000","data":"BAUGBw=="}}]},"outputTranscription":{"text":"Смотрю"}}}`)
	if read(page, websocket.MessageBinary) != "\x04\x05\x06\x07" {
		t.Fatal("missing voice audio")
	}
	write(vendor, websocket.MessageText, `{"serverContent":{"interrupted":true,"turnComplete":true}}`)
	if read(page, websocket.MessageText) != `{"type":"relay.interrupted"}` {
		t.Fatal("missing interruption")
	}
	for {
		evs, wake, _ := c.Events(0)
		if len(evs) >= 7 {
			if len(evs) != 7 || evs[0].Type != "ready" || evs[3].Role != "user" || evs[3].Text != "Открой файл" ||
				evs[4].Type != "task" || evs[4].ID != "call_1" || evs[6].Role != "assistant" || evs[6].Text != "Смотрю" {
				t.Fatalf("events: %+v", evs)
			}
			break
		}
		select {
		case <-wake:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := c.Say("Открыто", "call_1", true); err != nil {
		t.Fatal(err)
	}
	if got := read(vendor, websocket.MessageText); !strings.Contains(got, `"functionResponses":[{"id":"call_1"`) ||
		!strings.Contains(got, `"result":"Открыто"`) || !strings.Contains(got, `"scheduling":"WHEN_IDLE"`) {
		t.Fatal(got)
	}
	if len(handoffs) != 2 || <-handoffs != "task/agent/call_1/Открой файл" || <-handoffs != "result/agent/call_1/Открыто" {
		t.Fatal("duplicate or missing handoff")
	}
	if err := c.Say("Тихое обновление", "call_1", false); err != nil {
		t.Fatal(err)
	}
	if got := read(vendor, websocket.MessageText); !strings.Contains(got, `"turnComplete":false`) || strings.Contains(got, "functionResponses") {
		t.Fatal(got)
	}
	if err := c.Type("Привет"); err != nil {
		t.Fatal(err)
	}
	if got := read(vendor, websocket.MessageText); !strings.Contains(got, `"text":"Привет"`) || !strings.Contains(got, `"turnComplete":true`) {
		t.Fatal(got)
	}
	_ = page.CloseNow()
	select {
	case active := <-guard:
		if active {
			t.Fatal("call guard still active")
		}
	case <-ctx.Done():
		t.Fatal("audio disconnect did not end the call")
	}
}

func TestGeminiPlaybackQueuePreservesSpeechUntilInterrupted(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r := &relay{state: RelayConnected, note: func(string, string) {}}
	out, _, _ := r.attach(ctx, cancel)
	for i := range relayOutQueue {
		r.sendPCM([]byte{byte(i), 0})
	}
	done := make(chan struct{})
	go func() {
		r.sendPCM([]byte{relayOutQueue, 0})
		close(done)
	}()
	for i := range relayOutQueue + 1 {
		select {
		case got := <-out:
			if got.kind != websocket.MessageBinary || int(got.data[0]) != i {
				t.Fatalf("speech out of order at %d", i)
			}
		case <-ctx.Done():
			t.Fatal("lost speech while the page caught up")
		}
	}
	<-done
	for range relayOutQueue {
		r.sendPCM([]byte{1, 0})
	}
	r.sendPCM(nil)
	r.sendPCM([]byte{2, 0})
	if len(out) != 2 || (<-out).kind != websocket.MessageText || (<-out).data[0] != 2 {
		t.Fatal("an interruption should flush only the previous speech")
	}
}

func TestGeminiReadOnlyDigestAndFailures(t *testing.T) {
	if raw := geminiSetup("gemini-live-1", "Kore", ModeDigest, "read", false); bytes.Contains(raw, []byte("hand_over")) ||
		bytes.Contains(raw, []byte(`"tools"`)) {
		t.Fatalf("digest can act: %s", raw)
	}
	var m geminiMessage
	if err := json.Unmarshal([]byte(`{"toolCall":{"functionCalls":[{"id":"xyz","name":"hand_over","args":{"task":"do it"}}]}}`), &m); err != nil {
		t.Fatal(err)
	}
	c := &Call{mode: ModeDigest, wake: make(chan struct{})}
	new(geminiWire).receive(c, m)
	if evs, _, _ := c.Events(0); len(evs) > 0 {
		t.Fatalf("digest handed work over: %v", evs)
	}
	for reason, code := range map[string]string{
		"API key not valid: secret": CodeGeminiKey, "RESOURCE_EXHAUSTED secret": CodeGeminiQuota, "secret": CodeGeminiFailed,
	} {
		if got := geminiError(0, errors.New(reason)); got.Code != code || strings.Contains(got.Error(), "secret") {
			t.Fatal("unclassified error or leaked vendor message")
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "secret from Google", http.StatusTooManyRequests)
	}))
	defer srv.Close()
	s := New(Config{Dir: t.TempDir(), GeminiKey: func() (string, bool) { return "test-credential", true },
		Endpoints: Endpoints{GeminiLive: "ws" + strings.TrimPrefix(srv.URL, "http")}})
	if err := s.SaveSettings(Settings{Provider: RouteGemini}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Start(t.Context(), CallInput{Provider: RouteGemini, Relay: true})
	if e, ok := ErrorOf(err); !ok || e.Code != CodeGeminiQuota || strings.Contains(err.Error(), "secret") || len(s.calls) != 0 {
		t.Fatalf("unexpected failure: %v", err)
	}
}

func TestGeminiGoAwayStopsWithoutReplay(t *testing.T) {
	const drain = `{"goAway":{"timeLeft":"30s","reason":"private"}}`
	for _, phase := range []string{"setup", "active", "unexpected disconnect"} {
		t.Run(phase, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var attempts, tasks atomic.Int32
			peer := make(chan *websocket.Conn, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if attempts.Add(1) != 1 {
					http.Error(w, "unexpected reconnect", http.StatusConflict)
					return
				}
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				if _, _, err := ws.Read(ctx); err != nil {
					_ = ws.CloseNow()
					return
				}
				if phase == "setup" {
					_ = ws.Write(ctx, websocket.MessageText, []byte(drain))
					_ = ws.CloseNow()
					return
				}
				_ = ws.Write(ctx, websocket.MessageText, []byte(`{"setupComplete":{}}`))
				peer <- ws
			}))
			defer srv.Close()
			s := New(Config{Dir: t.TempDir(), GeminiKey: func() (string, bool) { return "synthetic", true },
				Endpoints: Endpoints{GeminiLive: "ws" + strings.TrimPrefix(srv.URL, "http")},
				Handoff:   func(_, _, _, _ string) { tasks.Add(1) },
			})
			if err := s.SaveSettings(Settings{Provider: RouteGemini}); err != nil {
				t.Fatal(err)
			}
			started, err := s.Start(ctx, CallInput{Provider: RouteGemini, Relay: true, Mode: ModeAgent})
			if phase == "setup" {
				e, ok := ErrorOf(err)
				if !ok || e.Code != CodeGeminiGoAway || e.Status != http.StatusServiceUnavailable ||
					strings.Contains(e.Detail, "private") || started != nil || attempts.Load() != 1 {
					t.Fatal("drain during setup must fail once with a sanitized error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer s.Hang(started.ID)
			ws := <-peer
			defer ws.CloseNow()
			c, err := s.Call(started.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, msg := range []string{
				`{"sessionResumptionUpdate":{"resumable":true,"newHandle":"private"}}`,
				`{"toolCall":{"functionCalls":[{"name":"hand_over","id":"one","args":{"task":"run once"}}]}}`,
				`{"sessionResumptionUpdate":{"resumable":false}}`,
			} {
				if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
					t.Fatal(err)
				}
			}
			if phase == "active" {
				if err := ws.Write(ctx, websocket.MessageBinary, []byte(drain)); err != nil {
					t.Fatal(err)
				}
				// No command or audio may follow the terminal notice.
				if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
					t.Fatal("expected prompt socket close without replay")
				}
			} else {
				_ = ws.CloseNow()
			}
			select {
			case <-c.ctx.Done():
			case <-ctx.Done():
				t.Fatal("call remained active")
			}
			events, _, done := c.Events(0)
			if !done || len(events) != 3 || events[0].Type != "task" || events[1].Type != "error" ||
				events[2].Type != "ended" || tasks.Load() != 1 || attempts.Load() != 1 ||
				bytes.Contains(frame(events), []byte("private")) || c.Type("late") == nil {
				t.Fatal("expected one handoff, sanitized error and terminal event without reconnect")
			}
			if phase == "active" {
				if events[1].Code != CodeGeminiGoAway || !strings.Contains(events[1].Message, "Gemini Live") {
					t.Fatal("missing distinct drain error")
				}
			} else if events[1].Message != CodeGeminiFailed {
				t.Fatal("unexpected disconnect was mistaken for a planned drain")
			}
		})
	}
}
