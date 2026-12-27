package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/checkpoints/scripttest"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

// The previous runtime's dispatcher and handlers answered the requests of testdata/changes-golden.json on the same files; the Go routes must answer
// alike: status, the headers a caller acts on, body.

type goldenAnswer struct {
	Status        int               `json:"status"`
	AnswerHeaders map[string]string `json:"answerHeaders"`
	Answer        *string           `json:"answer"`
	AnswerSha1    string            `json:"answerSha1"`
}

type goldenStep struct {
	Actions []scripttest.Action `json:"actions"`
	Request *struct {
		Method  string            `json:"method"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Body    json.RawMessage   `json:"body"`
	} `json:"request"`
	Answer *goldenAnswer `json:"answer"`
}

// goldenRouter is a gate with the timeline and fsread slices on and the test's auth: the cookie session-token=good is
// a page session, x-cli-token the runtime's token.
func goldenRouter(t *testing.T, w *scripttest.World, token string, add func(f *gate.Gate, d deps)) *gate.Gate {
	data := filepath.Join(w.Root, "data")
	_ = os.WriteFile(filepath.Join(data, "state-mode.json"), []byte(`{"goSlices":["timeline","fsread"]}`), 0o600)
	f, err := gate.New(gate.Config{Upstream: "127.0.0.1:1", DataDir: data})
	if err != nil {
		t.Fatal(err)
	}
	sessionOK := func(r *http.Request) bool { return strings.Contains(r.Header.Get("Cookie"), "session-token=good") }
	d := deps{Home: filepath.Join(w.Root, "home"), DataDir: data, SessionOK: sessionOK,
		APIRefusal: func(r *http.Request) (int, any, http.Header, bool) {
			if sessionOK(r) || r.Header.Get("x-cli-token") == token {
				return 0, nil, nil, false
			}
			return http.StatusUnauthorized, map[string]string{"error": "Unauthorized"}, http.Header{"Content-Type": {"application/json"}}, true
		}}
	add(f, d)
	return f
}

func replayGolden(t *testing.T, file string, add func(f *gate.Gate, d deps)) {
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var golden struct {
		Token string       `json:"token"`
		Steps []goldenStep `json:"steps"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	w := scripttest.New(t, nil)
	f := goldenRouter(t, w, golden.Token, add)
	lastETag := ""
	for i, step := range golden.Steps {
		w.Apply(step.Actions)
		if step.Request == nil {
			continue
		}
		rq := step.Request
		var body string
		if len(rq.Body) > 0 {
			var s string
			var pad struct{ Padding int }
			if json.Unmarshal(rq.Body, &s) == nil {
				body = strings.ReplaceAll(s, "$ROOT", w.Root)
			} else if json.Unmarshal(rq.Body, &pad) == nil {
				body = `{"x":"` + strings.Repeat("a", pad.Padding) + `"}`
			}
		}
		r := httptest.NewRequest(rq.Method, strings.ReplaceAll(rq.URL, "$ROOT", w.Root), strings.NewReader(body))
		for k, v := range rq.Headers {
			switch v {
			case "TOKEN":
				v = golden.Token
			case "ETAG":
				v = lastETag
			}
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		f.ServeHTTP(rec, r)
		res := rec.Result()
		got := w.Scrub(rec.Body.String())
		want := step.Answer
		name := rq.Method + " " + rq.URL
		if res.StatusCode != want.Status {
			t.Errorf("%d %s: status %d, want %d (%s)", i, name, res.StatusCode, want.Status, got)
			continue
		}
		if want.Answer != nil && got != *want.Answer {
			t.Errorf("%d %s:\n got %s\nwant %s", i, name, got, *want.Answer)
		}
		if want.AnswerSha1 != "" {
			if sum := sha1.Sum([]byte(got)); hex.EncodeToString(sum[:]) != want.AnswerSha1 {
				t.Errorf("%d %s: long answer differs (%d bytes): %.300s", i, name, len(got), got)
			}
		}
		for _, k := range []string{"content-type", "etag", "allow", "cache-control"} {
			g, wv := res.Header.Get(k), want.AnswerHeaders[k]
			if k == "etag" && wv != "" && (want.Answer == nil || strings.Contains(*want.Answer, "$ROOT")) {
				// The body names the temporary folder: the tag must be that of the bytes sent.
				if g != nodejson.ETag(rec.Body.Bytes()) {
					t.Errorf("%d %s: etag %q is not the body's", i, name, g)
				}
				continue
			}
			if g != wv {
				t.Errorf("%d %s: %s %q, want %q", i, name, k, g, wv)
			}
		}
		if e := res.Header.Get("ETag"); e != "" {
			lastETag = e
		}
	}
}
