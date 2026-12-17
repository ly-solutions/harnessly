package mediagen

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/extproviders"
)

type fixtureQwen struct {
	p   extproviders.Provider
	key string
}

func (r fixtureQwen) List() ([]extproviders.View, error) {
	p := r.p
	return []extproviders.View{{ID: p.ID, Name: p.Name, API: p.API, BaseURL: p.BaseURL, HasKey: true, Models: p.Models, Proxied: p.Proxied()}}, nil
}
func (r fixtureQwen) Get(id string) (extproviders.Provider, error) {
	if id != r.p.ID {
		return extproviders.Provider{}, os.ErrNotExist
	}
	return r.p, nil
}
func (r fixtureQwen) Key(p extproviders.Provider) (string, error) {
	if r.key != "" {
		return r.key, nil
	}
	return "fixture-media-key", nil
}

func TestQwenMediaJobs(t *testing.T) {
	const transcript = "First sentence.\nSecond sentence."
	recording := filepath.Join(t.TempDir(), "example.wav")
	if err := os.WriteFile(recording, []byte("fixture-wave"), 0600); err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	var creates, polls atomic.Int32
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/result" {
			if r.Header.Get("Authorization") != "" {
				t.Error("unexpected authorization on result file")
			}
			_, _ = w.Write([]byte("generated media"))
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture-media-key" {
			t.Error("wrong account")
			http.Error(w, "denied", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/gateway/api/v1/tasks/clip":
			if polls.Add(1) == 1 {
				fmt.Fprint(w, `{"output":{"task_status":"RUNNING"}}`)
			} else {
				fmt.Fprintf(w, `{"output":{"task_status":"SUCCEEDED","video_url":%q}}`, server.URL+"/result")
			}
		case "/gateway/api/v1/services/aigc/video-generation/video-synthesis", "/gateway/api/v1/services/audio/tts/SpeechSynthesizer", "/gateway/api/v1/services/aigc/multimodal-generation/generation":
			creates.Add(1)
			var body struct {
				Model      string
				Input      json.RawMessage
				Parameters map[string]any
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			switch body.Model {
			case "wan3.0-video":
				if !strings.HasSuffix(r.URL.Path, "/video-synthesis") || r.Header.Get("X-DashScope-Async") != "enable" || body.Parameters["duration"] != float64(5) {
					t.Errorf("video contract: %s %v", r.URL.Path, body.Parameters)
				}
				fmt.Fprint(w, `{"output":{"task_status":"PENDING","task_id":"clip"}}`)
			case "qwen-audio-3.0-asr-flash":
				if !strings.Contains(string(body.Input), "data:audio/wav;base64,") || body.Parameters["format"] != "wav" {
					t.Errorf("ASR input %s", body.Input)
				}
				fmt.Fprintf(w, `{"output":{"text":%q,"sentence":{"text":"Second sentence."}}}`, transcript)
			case "qwen-audio-3.0-tts-plus":
				if !strings.HasSuffix(r.URL.Path, "/SpeechSynthesizer") || !strings.Contains(string(body.Input), `"text":"Hello"`) {
					t.Errorf("TTS request: %s", body.Input)
				}
				fmt.Fprintf(w, `{"output":{"audio":{"url":%q}}}`, server.URL+"/result")
			default:
				if !strings.Contains(string(body.Input), `"messages"`) {
					t.Errorf("image request: %s", body.Input)
				}
				fmt.Fprintf(w, `{"output":{"choices":[{"message":{"content":[{"image":%q}]}}]}}`, server.URL+"/result")
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	p := extproviders.Provider{ID: "example", Name: "Example", BaseURL: server.URL + "/gateway/apps/anthropic", API: extproviders.APIAnthropic}
	for _, m := range []string{"wan3.0-video", "qwen-image-3.0-pro", "wan2.7-image", "wan2.7-image-pro", "qwen-audio-3.0-tts-plus", "qwen-audio-3.0-asr-flash", "qwen-audio-3.0-realtime-plus", "chat-only"} {
		p.Models = append(p.Models, extproviders.Model{ID: m})
	}
	svc := &Service{Dir: t.TempDir(), Registry: fixtureQwen{p: p}, AllowHTTP: true, PollFirst: time.Millisecond, PollMax: time.Millisecond}
	catalog, err := svc.Catalog()
	if err != nil || len(catalog) != 7 {
		t.Fatalf("catalog: %v %v", catalog, err)
	}
	for _, offer := range catalog {
		if offer.Operation == "realtime" {
			if offer.Unavailable != "cost-cap" {
				t.Fatalf("unavailable realtime: %+v", offer)
			}
			continue
		}
		req := Request{Provider: p.ID, Model: offer.Model, Operation: offer.Operation, Kind: operationKind(offer.Operation), Prompt: "Hello"}
		if offer.Operation == "transcribe" {
			req.Prompt = ""
			req.InputAudio = recording
			req.FrameOK = func(path string) bool { real, _ := filepath.EvalSymlinks(recording); return path == real }
		}
		snap, err := svc.Start(req)
		if err != nil {
			t.Fatal(err)
		}
		snap, _ = svc.Wait(t.Context(), snap.ID)
		if snap.State != Done || len(snap.Files) != 1 {
			t.Fatalf("%s: %+v", offer.Model, snap)
		}
		body, err := os.ReadFile(snap.Files[0].Path)
		if err != nil {
			t.Fatal(err)
		}
		if offer.Operation == "transcribe" {
			if snap.Text != transcript || string(body) != transcript || !strings.HasSuffix(Report(snap), "Transcript:\n"+transcript) {
				t.Fatal("incomplete transcript")
			}
		} else if string(body) != "generated media" {
			t.Fatal("missing artifact")
		}
	}
	if creates.Load() != 6 || polls.Load() != 2 {
		t.Fatalf("submitted %d, polled %d", creates.Load(), polls.Load())
	}
	for _, bad := range []Request{{Provider: p.ID, Model: "chat-only", Kind: extproviders.KindVideo, Prompt: "x"}, {Provider: p.ID, Model: "qwen-audio-3.0-asr-flash", Kind: extproviders.KindTranscript, InputAudio: recording}, {Provider: p.ID, Model: "qwen-audio-3.0-realtime-plus", Kind: extproviders.KindAudio, InputAudio: recording}} {
		if _, err := svc.Start(bad); err == nil {
			t.Error("accepted unavailable operation")
		}
	}
	for _, raw := range []string{"https://token-plan.maas.qwencloudapi.com/apps/anthropic", "https://ap-southeast-1.maas.qwencloudapi.com/compatible-mode/v1"} {
		origin, ok := qwenBase(raw, false)
		if !ok || !strings.HasPrefix(raw, origin+"/") {
			t.Errorf("different media origin for %s", raw)
		}
	}
}

func TestQwenRealtimeAndUnavailableModelOffers(t *testing.T) {
	const model = "qwen-audio-3.0-realtime-plus"
	original := filepath.Join(t.TempDir(), "question.wav")
	if err := os.WriteFile(original, []byte("synthetic recorded speech"), 0600); err != nil {
		t.Fatal(err)
	}
	p := extproviders.Provider{ID: "gateway", API: extproviders.APIOpenAI, Name: "Example", BaseURL: "https://example.test/mount/compatible-mode/v1", Models: []extproviders.Model{{ID: model}}}
	s := &Service{Dir: t.TempDir(), Registry: fixtureQwen{p: p, key: "sk-sp-fixture"}}
	checkReason := func(want string) {
		t.Helper()
		rows, err := s.Catalog()
		if err != nil || len(rows) != 1 || rows[0].Unavailable != want || !rows[0].Proxied {
			t.Fatalf("catalog: %v %v", rows, err)
		}
	}
	checkReason("native-route")
	s.Realtime = func(_ context.Context, base, key, modelID string, recording []byte) ([]byte, string, error) {
		if string(recording) != "synthetic recorded speech" || base != "https://example.test/mount" || key != "sk-sp-fixture" || modelID != model {
			t.Errorf("realtime input: %q", recording)
		}
		return []byte("synthetic WAV"), "All the response.", nil
	}
	checkReason("")
	req := Request{Operation: "realtime", Kind: extproviders.KindAudio, Provider: p.ID, Model: model, InputAudio: original, FrameOK: func(string) bool { return true }}
	queued, err := s.Start(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := s.Wait(t.Context(), queued.ID)
	if got.State != Done || len(got.Files) != 2 || got.Text != "All the response." || got.Billing != "token-plan" {
		t.Fatalf("result: %+v", got)
	}
	for n, want := range []string{"synthetic WAV", "All the response."} {
		raw, err := os.ReadFile(got.Files[n].Path)
		if err != nil || string(raw) != want {
			t.Fatalf("artifact %d: %s %v", n, raw, err)
		}
	}
	p.BaseURL = "https://example.test/only-chat/v1"
	s.Registry = fixtureQwen{p: p}
	checkReason("native-route")
	p.BaseURL = "https://token-plan.maas.qwencloudapi.com/apps/anthropic"
	s.Registry = fixtureQwen{p: p}
	checkReason("credentials")
	p.BaseURL = "https://ap-southeast-1.maas.qwencloudapi.com/apps/anthropic"
	s.Registry = fixtureQwen{p: p}
	checkReason("cost-cap")
	if _, err := s.Start(req); err == nil {
		t.Fatal("unpriced realtime was submitted")
	}
}

func TestQwenBudgetSurvivesRestartBeforeProviderReturns(t *testing.T) {
	dir := t.TempDir()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		recovered := &Service{Dir: dir}
		jobs := recovered.List("chat", "")
		if len(jobs) != 1 || jobs[0].State != Failed || !jobs[0].Submitted || recovered.spentToday() <= 0 {
			t.Errorf("reservation missing during provider call: %+v", jobs)
		}
		fmt.Fprint(w, `{"output":{"text":"Hello"}}`)
	}))
	defer server.Close()
	const model = "qwen-audio-3.0-asr-flash"
	p := extproviders.Provider{ID: "studio", API: extproviders.APIOpenAI, BaseURL: server.URL + "/compatible-mode/v1", Models: []extproviders.Model{{ID: model}}}
	recording := filepath.Join(t.TempDir(), "recording.wav")
	if err := os.WriteFile(recording, []byte("fixture WAV input"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(output string) Snapshot {
		t.Helper()
		s := &Service{Registry: fixtureQwen{p: p}, AllowHTTP: true, Dir: output}
		snap, err := s.Start(Request{Kind: extproviders.KindTranscript, Model: model, Provider: p.ID, Conv: "chat", InputAudio: recording, FrameOK: func(string) bool { return true }})
		if err != nil {
			t.Fatal(err)
		}
		snap, _ = s.Wait(t.Context(), snap.ID)
		return snap
	}
	if got := run(dir); got.State != Done {
		t.Fatalf("transcription: %+v", got)
	}
	if got := run(filepath.Join(recording, "jobs")); got.State != Failed || !strings.Contains(got.Error, "budget reservation") || calls.Load() != 1 {
		t.Fatalf("failed reservation: %+v, provider received %d calls", got, calls.Load())
	}
}

func TestQwenSpeechURL(t *testing.T) {
	const host = "dashscope-result-sgp.oss-ap-southeast-1.aliyuncs.com"
	const signed = host + "/a%2Fb+1.mp3?Expires=42&Signature=a%2Bb%2F%3D&x=1&x=2"
	if got := qwenSpeechURL("http://" + signed); got != "https://"+signed {
		t.Fatal("expected HTTPS with original signed path and query")
	}
	for _, raw := range []string{
		"https://" + signed,
		"http://example.com/audio",
		"http://" + host + ".example.com/audio",
		"http://" + host + "@example.com/audio",
		"http://" + host + ":8080/audio",
	} {
		if qwenSpeechURL(raw) != raw {
			t.Errorf("unexpected rewrite of %q", raw)
		}
	}
}
