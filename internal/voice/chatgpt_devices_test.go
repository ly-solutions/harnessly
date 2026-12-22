package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/ly-solutions/harnessly/internal/voice/cloud"
)

// spoken is words (numbers from 1) as sound: 300 ms of one value each, and a pause after them.
func spoken(words ...int) []byte {
	var b []byte
	quiet := func(ms int) { b = append(b, make([]byte, ms*32)...) }
	for _, w := range words {
		for range 300 * 16 {
			b = binary.LittleEndian.AppendUint16(b, uint16(3000+100*w))
		}
		quiet(60)
	}
	quiet(600)
	return b
}

// planServer stands in for the ChatGPT plan: it writes down the numbers of the words it hears.
func planServer(t *testing.T, refuse func() int) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var heard []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer plan-token" {
			t.Errorf("the sign-in did not come")
		}
		f, _, err := r.FormFile("file")
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wav, _ := io.ReadAll(f)
		var words []string
		last := 0
		for i := 44; i+1 < len(wav); i += 2 {
			v := int(int16(binary.LittleEndian.Uint16(wav[i:])))
			if v != 0 && v != last {
				words = append(words, fmt.Sprintf("w%d", (v-3000)/100))
			}
			last = v
		}
		text := strings.Join(words, " ")
		mu.Lock()
		heard = append(heard, text)
		mu.Unlock()
		if status := refuse(); status != 0 {
			w.WriteHeader(status)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"text": text})
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), heard...) }
}

// device is one page's dictation socket.
type device struct {
	t    *testing.T
	ws   *websocket.Conn
	msgs chan map[string]string
}

func openDevice(t *testing.T, url, start string) *device {
	t.Helper()
	d := dialDevice(t, url, start)
	d.until("ready", "")
	return d
}

// dialDevice starts a dictation without waiting for the machine to be ready.
func dialDevice(t *testing.T, url, start string) *device {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+"/api/voice", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	d := &device{t: t, ws: ws, msgs: make(chan map[string]string, 64)}
	go func() {
		defer close(d.msgs)
		for {
			_, raw, err := ws.Read(ctx)
			if err != nil {
				return
			}
			if strings.Contains(string(raw), "plan-token") {
				t.Errorf("the token reached the page")
			}
			var m map[string]string
			if json.Unmarshal(raw, &m) == nil {
				d.msgs <- m
			}
		}
	}()
	d.text(start)
	return d
}

func (d *device) text(s string) {
	_ = d.ws.Write(context.Background(), websocket.MessageText, []byte(s))
}
func (d *device) sound(b []byte) {
	for len(b) > 0 {
		n := min(8000, len(b))
		_ = d.ws.Write(context.Background(), websocket.MessageBinary, b[:n])
		b = b[n:]
	}
}

// until reads on to the message of the type, with the text when one is given.
func (d *device) until(typ, text string) map[string]string {
	d.t.Helper()
	end := time.After(15 * time.Second)
	var seen []map[string]string
	for {
		select {
		case m, ok := <-d.msgs:
			if !ok {
				d.t.Fatalf("closed before %s %q; got %v", typ, text, seen)
			}
			seen = append(seen, m)
			if m["type"] == typ && (text == "" || m["text"] == text) {
				return m
			}
		case <-end:
			d.t.Fatalf("no %s %q; got %v", typ, text, seen)
		}
	}
}

const liveStart = `{"type":"start","lang":"ru","engine":"chatgpt","live":true}`

func planVoice(t *testing.T, endpoint string) (*httptest.Server, func() string) {
	t.Helper()
	voice, log := planRuntime(t, endpoint)
	srv := httptest.NewServer(voice)
	t.Cleanup(srv.Close)
	return srv, log
}

func planRuntime(t *testing.T, endpoint string) (*Server, func() string) {
	t.Helper()
	// The page of these tests sends the samples themselves, so the decoder has nothing to do.
	decoder := filepath.Join(t.TempDir(), "decoder")
	if err := os.WriteFile(decoder, []byte("#!/bin/sh\nexec cat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	log := &strings.Builder{}
	voice := New(Config{
		FFmpeg:      decoder,
		Credentials: func(string) (string, string, error) { return "plan-token", "acc", nil },
		Log: func(_, msg string, kv ...any) {
			mu.Lock()
			defer mu.Unlock()
			fmt.Fprintln(log, msg, kv)
		},
		Cloud: map[string]cloud.Func{"chatgpt": func(ctx context.Context, o cloud.Options, audio <-chan []byte, ev cloud.Events) {
			o.Endpoint = endpoint
			cloud.ChatGPT(ctx, o, audio, ev)
		}},
	})
	return voice, func() string { mu.Lock(); defer mu.Unlock(); return log.String() }
}

// Two devices dictate on one plan at once: each gets its own words while it speaks, and one that goes away in the middle
// neither stops nor changes the other.
func TestChatGPTTwoDevices(t *testing.T) {
	plan, heard := planServer(t, func() int { return 0 })
	srv, log := planVoice(t, plan.URL)

	laptop := openDevice(t, srv.URL, liveStart)
	phone := openDevice(t, srv.URL, liveStart)
	laptop.sound(spoken(1, 2))
	phone.sound(spoken(11, 12))
	laptop.until("partial", "w1 w2")
	phone.until("partial", "w11 w12")
	phone.sound(spoken(13))
	phone.until("partial", "w11 w12 w13")

	_ = phone.ws.CloseNow()
	laptop.sound(spoken(3))
	laptop.until("partial", "w1 w2 w3")
	laptop.text(`{"type":"stop"}`)
	laptop.until("final", "w1 w2 w3")

	again := openDevice(t, srv.URL, liveStart)
	again.sound(spoken(14))
	again.until("partial", "w14")
	again.text(`{"type":"stop"}`)
	again.until("final", "w14")

	for _, text := range heard() {
		if strings.Contains(text, "w1 ") && strings.Contains(text, "w11") {
			t.Fatalf("one recording has the words of both: %q", text)
		}
	}
	if text := log(); strings.Contains(text, "plan-token") || strings.Contains(text, "w1 w2") {
		t.Fatalf("the log has the token or the words:\n%s", text)
	}
}

// Without the page's word that the person agreed to it, nothing is sent before the stop.
func TestChatGPTWholeWithoutLive(t *testing.T) {
	plan, heard := planServer(t, func() int { return 0 })
	srv, _ := planVoice(t, plan.URL)
	d := openDevice(t, srv.URL, `{"type":"start","lang":"ru","engine":"chatgpt"}`)
	d.sound(spoken(1, 2))
	d.sound(spoken(3))
	time.Sleep(300 * time.Millisecond)
	if got := heard(); len(got) != 0 {
		t.Fatalf("sent before the stop: %q", got)
	}
	d.text(`{"type":"stop"}`)
	d.until("final", "w1 w2 w3")
	if got := heard(); len(got) != 1 {
		t.Fatalf("requests: %q", got)
	}
}

// The plan's limit is told while the person speaks, with a code for the page and words for the person, and once more as
// the reason when there is no text at the stop.
func TestChatGPTLimitNotice(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	plan, _ := planServer(t, func() int { return http.StatusTooManyRequests })
	srv, _ := planVoice(t, plan.URL)
	d := openDevice(t, srv.URL, liveStart)
	d.sound(spoken(1, 2))
	if m := d.until("notice", ""); m["code"] != cloud.NoticeLimit || !strings.Contains(m["message"], "limit is reached") {
		t.Fatalf("notice: %v", m)
	}
	d.sound(spoken(3))
	d.text(`{"type":"stop"}`)
	if m := d.until("error", ""); m["code"] != "failed" || !strings.Contains(m["message"], "limit is reached") {
		t.Fatalf("error: %v", m)
	}
}

// A recording recognized after its dictation broke off is not cut finer than the plan needs: less than a minute goes as one.
func TestChatGPTWholeRecording(t *testing.T) {
	plan, heard := planServer(t, func() int { return 0 })
	voice, _ := planRuntime(t, plan.URL)
	var recording []byte
	for len(recording) < 55*32000 { // 55 s
		recording = append(recording, spoken(1, 2, 3)...)
	}
	text, _, err := voice.Transcribe(context.Background(), bytes.NewReader(recording), "ru", "chatgpt")
	if err != nil || strings.Count(text, "w1 w2 w3") != strings.Count(string(recording), string(spoken(1, 2, 3))) {
		t.Fatalf("%v: %q", err, text)
	}
	if got := heard(); len(got) != 1 {
		t.Fatalf("%d requests", len(got))
	}
}
