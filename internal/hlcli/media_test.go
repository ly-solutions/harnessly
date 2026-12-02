package hlcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMediaCLIListsModelsAndReturnsTheTranscript(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != mediaPath || r.Header.Get("x-cli-token") != "tok" {
			t.Errorf("runtime access: %s", r.URL.Path)
			w.WriteHeader(403)
			return
		}
		switch {
		case r.URL.Query().Get("catalog") == "1":
			fmt.Fprint(w, `{"models":[{"provider":"studio","model":"asr","operation":"transcribe"},{"provider":"studio","model":"live","operation":"realtime","unavailable":"cost-cap"}]}`)
		case r.Method == "POST":
			var in map[string]any
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				t.Error(err)
			}
			if in["kind"] != "transcript" || in["model"] != "asr" || in["provider"] != "studio" || in["inputAudio"] != "/work/example.wav" {
				t.Errorf("CLI request = %v", in)
			}
			fmt.Fprint(w, `{"id":"job-1","state":"queued"}`)
		case r.URL.Query().Get("id") == "job-1":
			fmt.Fprint(w, `{"id":"job-1","state":"done","text":"First.\nSecond.","files":[{"path":"/results/transcript.txt"}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	res := runConn(t, server.URL, "media", "models")
	if res.code != 0 || !strings.Contains(res.out, "studio\tasr\ttranscribe") || !strings.Contains(res.out, "cost-cap") {
		t.Fatalf("catalog: %+v", res)
	}
	args := []string{"media", "transcribe", "--provider", "studio", "--model", "asr", "--input", "/work/example.wav"}
	res = runConn(t, server.URL, args...)
	if res.code != 0 || res.out != "First.\nSecond.\n/results/transcript.txt\n" {
		t.Fatalf("result: %+v", res)
	}
	res = runConn(t, server.URL, append(args, "--async")...)
	if res.code != 0 || res.out != "job-1\n" {
		t.Fatalf("queued: %+v", res)
	}
}
