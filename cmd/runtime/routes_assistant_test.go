package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func assistantServer(t *testing.T) (*httptest.Server, func(method, path, body string, hdr ...string) (int, map[string]any)) {
	t.Helper()
	d := deps{DataDir: t.TempDir(), SessionOK: func(r *http.Request) bool { return r.Header.Get("X-Session") == "1" }}
	var mux http.ServeMux
	for _, rt := range assistantRoutes(d) {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if rt.Match(r) {
				rt.Handler.ServeHTTP(w, r)
			}
		})
		break
	}
	srv := httptest.NewServer(&mux)
	t.Cleanup(srv.Close)
	do := func(method, path, body string, hdr ...string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+platformAPI+"/assistant"+path, strings.NewReader(body))
		req.Header.Set("X-Session", "1")
		req.Header.Set("Content-Type", "application/json")
		for i := 0; i+1 < len(hdr); i += 2 {
			req.Header.Set(hdr[i], hdr[i+1])
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}
	return srv, do
}

func TestAssistantRoutesFlow(t *testing.T) {
	_, do := assistantServer(t)
	code, out := do("POST", "/lines", `{"lines":[{"role":"user","text":"привет"},{"role":"event","kind":"sent","chat":"c1","text":"Передал","detail":"промпт"}]}`)
	if code != 200 || out["rev"].(float64) != 1 || len(out["lines"].([]any)) != 2 {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ = do("POST", "/chats", `{"conv":"c1","title":"Лендинг"}`); code != 200 {
		t.Fatal(code)
	}
	if code, _ = do("PUT", "/focus", `{"conv":"c1"}`); code != 200 {
		t.Fatal(code)
	}
	_, out = do("GET", "", "")
	talk := out["talk"].(map[string]any)
	if talk["focus"] != "c1" || len(talk["chats"].([]any)) != 1 || len(talk["lines"].([]any)) != 2 {
		t.Fatalf("%v", talk)
	}
	if code, _ = do("DELETE", "/chats/c1", ""); code != 200 {
		t.Fatal(code)
	}
	if _, out = do("GET", "", ""); out["talk"].(map[string]any)["focus"] != nil {
		t.Fatal("focus not cleared")
	}
	if code, _ = do("PUT", "/focus", `{"conv":null}`); code != 200 {
		t.Fatal(code)
	}
	if code, _ = do("DELETE", "/lines", ""); code != 200 {
		t.Fatal(code)
	}
	if _, out = do("GET", "", ""); len(out["talk"].(map[string]any)["lines"].([]any)) != 0 {
		t.Fatal("not cleared")
	}
}

func TestAssistantRoutesRefuseBadInput(t *testing.T) {
	_, do := assistantServer(t)
	for _, c := range [][3]string{
		{"POST", "/lines", `garbage`},
		{"POST", "/lines", `{"lines":[{"role":"robot","text":"x"}]}`},
		{"POST", "/lines", `{"lines":[]}`},
		{"POST", "/chats", `{"title":"x"}`},
		{"PUT", "/focus", `[1]`},
	} {
		if code, out := do(c[0], c[1], c[2]); code != 400 || out["error"] == nil {
			t.Errorf("%v: %d %v", c, code, out)
		}
	}
	if code, _ := do("GET", "/nope", ""); code != 404 {
		t.Errorf("unknown: %d", code)
	}
}

func TestAssistantRoutesWantTheOwnPage(t *testing.T) {
	_, do := assistantServer(t)
	if code, _ := do("GET", "", "", "X-Session", "0"); code != 401 {
		t.Errorf("no session: %d", code)
	}
	if code, _ := do("POST", "/lines", `{"lines":[{"role":"user","text":"x"}]}`, "Sec-Fetch-Site", "cross-site"); code != 403 {
		t.Errorf("cross-site: %d", code)
	}
}

func TestAssistantStreamTellsTheRev(t *testing.T) {
	srv, do := assistantServer(t)
	req, _ := http.NewRequest("GET", srv.URL+platformAPI+"/assistant/stream", nil)
	req.Header.Set("X-Session", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatal(ct)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Scan() // ": open": the subscription is made before it is written
	go do("POST", "/lines", `{"lines":[{"role":"user","text":"x"}]}`)
	done := make(chan string, 1)
	go func() {
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "data:") {
				done <- sc.Text()
				return
			}
		}
	}()
	select {
	case line := <-done:
		if line != `data: {"rev":1}` {
			t.Fatal(line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
}
