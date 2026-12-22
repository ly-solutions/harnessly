package voice

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/voice/cloud"
)

// hereRuntime is a machine with the ChatGPT plan at endpoint and a model of its own that is ready (or not).
func hereRuntime(t *testing.T, endpoint string, signedIn, ready bool) (*Server, *fakeService) {
	t.Helper()
	svc := &fakeService{path: filepath.Join(t.TempDir(), "asr.sock")}
	svc.listen(t)
	t.Cleanup(func() { _ = svc.ln.Close() })
	voice, _ := planRuntime(t, endpoint)
	voice.cfg.Socket = svc.path
	voice.cfg.Here = func() bool { return ready }
	if !signedIn {
		voice.cfg.Credentials = func(string) (string, string, error) { return "", "", errors.New("no login") }
	}
	return voice, svc
}

func neverAsked(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the plan was asked") }))
	t.Cleanup(srv.Close)
	return srv
}

// Without a sign-in the machine's own model hears the dictation from its first word, and the page is told why.
func TestNoLoginIsRecognizedHere(t *testing.T) {
	voice, _ := hereRuntime(t, neverAsked(t).URL, false, true)
	srv := httptest.NewServer(voice)
	defer srv.Close()
	d := dialDevice(t, srv.URL, liveStart)
	if m := d.until("notice", ""); m["code"] != "local" || m["reason"] != cloud.NoticeNone || m["message"] == "" {
		t.Fatalf("notice: %v", m)
	}
	d.until("ready", "")
	d.sound(spoken(1, 2))
	d.text(`{"type":"stop"}`)
	if m := d.until("final", ""); !strings.HasPrefix(m["text"], "pcm ") {
		t.Fatalf("final: %v", m)
	}
}

// What the plan refused at the stop is recognized here, whole (the stand-in decoder leaves the 44 bytes of the WAV header in).
func TestRefusedPlanIsRecognizedHere(t *testing.T) {
	for status, why := range map[int]string{
		http.StatusUnauthorized: cloud.NoticeLogin, http.StatusTooManyRequests: cloud.NoticeLimit, http.StatusForbidden: cloud.NoticeClosed,
	} {
		plan, heard := planServer(t, func() int { return status })
		voice, _ := hereRuntime(t, plan.URL, true, true)
		srv := httptest.NewServer(voice)
		d := openDevice(t, srv.URL, `{"type":"start","lang":"ru","engine":"chatgpt"}`)
		sound := spoken(1, 2, 3)
		d.sound(sound)
		d.text(`{"type":"stop"}`)
		if m := d.until("notice", ""); m["code"] != "local" || m["reason"] != why {
			t.Fatalf("%d: %v", status, m)
		}
		if m := d.until("final", ""); !strings.HasPrefix(m["text"], "pcm "+strconv.Itoa(len(sound)+44)+" ") {
			t.Fatalf("%d: heard %q of %d bytes", status, m["text"], len(sound))
		}
		if len(heard()) == 0 {
			t.Fatalf("%d: the plan was not asked first", status)
		}
		srv.Close()
	}
}

// A machine without a ready model of its own says why there is no text, with a reason the page has a button for.
func TestNoLoginAndNoModelHere(t *testing.T) {
	voice, _ := hereRuntime(t, neverAsked(t).URL, false, false)
	srv := httptest.NewServer(voice)
	defer srv.Close()
	d := dialDevice(t, srv.URL, liveStart)
	if m := d.until("error", ""); m["reason"] != cloud.NoticeNone || m["code"] != "failed" || strings.Contains(m["message"], "codex login") {
		t.Fatalf("%v", m)
	}
	_, _, err := voice.Transcribe(context.Background(), bytes.NewReader(spoken(1)), "ru", "chatgpt")
	var verr *Error
	if !errors.As(err, &verr) || verr.Why != cloud.NoticeNone || verr.Unavailable {
		t.Fatalf("%v", err)
	}
}

// A recording sent whole: the plan is asked first, and once it refused, the rest is not sent to it again. The own model
// gets pieces it can take.
func TestWholeRecordingHere(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var recording []byte
	for len(recording) < 100*32000 { // 100 s: two pieces for the plan
		recording = append(recording, spoken(1, 2, 3)...)
	}
	plan, heard := planServer(t, func() int { return http.StatusTooManyRequests })
	voice, _ := hereRuntime(t, plan.URL, true, true)
	text, here, err := voice.Transcribe(ctx, bytes.NewReader(recording), "ru", "chatgpt")
	if err != nil || here != cloud.NoticeLimit || strings.Count(text, "pcm ") < 7 {
		t.Fatalf("%v here %q: %q", err, here, text)
	}
	if got := heard(); len(got) != 1 {
		t.Fatalf("the plan was asked %d times", len(got))
	}

	voice, svc := hereRuntime(t, neverAsked(t).URL, false, true)
	text, here, err = voice.Transcribe(ctx, bytes.NewReader(recording), "ru", "chatgpt")
	if err != nil || here != cloud.NoticeNone || strings.Count(text, "pcm ") < 7 {
		t.Fatalf("%v here %q: %q", err, here, text)
	}
	svc.mu.Lock()
	svc.mode = "error-before-ready"
	svc.mu.Unlock()
	_, _, err = voice.Transcribe(ctx, bytes.NewReader(spoken(1)), "ru", "chatgpt")
	var verr *Error
	if !errors.As(err, &verr) || verr.Why != cloud.NoticeNone {
		t.Fatalf("the own model failed too: %v", err)
	}
}

// Another cloud's failure is never made up for: the person picked it, and its key is theirs to look at.
func TestOnlyThePlanFallsBack(t *testing.T) {
	voice, _ := hereRuntime(t, neverAsked(t).URL, false, true)
	_, _, err := voice.Transcribe(context.Background(), bytes.NewReader(spoken(1)), "ru", "openai")
	var verr *Error
	if !errors.As(err, &verr) || verr.Why != "" {
		t.Fatalf("%v", err)
	}
}
