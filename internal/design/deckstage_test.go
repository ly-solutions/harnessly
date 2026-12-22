package design

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	goodBoard = `<!doctype html><html><body><h1>Good</h1></body></html>`
	// The page of this one never answers again a moment after it has loaded.
	hungBoard = `<!doctype html><html><body><h1>Hung</h1><script>addEventListener('load',()=>setTimeout(()=>{for(;;);},100))</script></body></html>`
)

func shortStall(t *testing.T) {
	prev := deckStallWait
	deckStallWait = [2]time.Duration{3 * time.Second, 3 * time.Second}
	t.Cleanup(func() { deckStallWait = prev })
}

func TestExportNamesTheSlideThatHangs(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	shortStall(t)
	l := readyLibrary(t, map[string]string{"A.dc.html": goodBoard, "B.dc.html": hungBoard, "C.dc.html": goodBoard}, nil)
	for _, f := range []DeckExportFormat{DeckExportPDF, DeckExportPNG, DeckExportHTML, DeckExportPPTX} {
		t.Run(string(f), func(t *testing.T) {
			began := time.Now()
			j, _ := exported(t, l, f, "")
			if j.State != DeckJobFailed || j.Error == nil || !strings.Contains(*j.Error, "slide 2 of 3 «B»") || !strings.Contains(*j.Error, "does not answer") {
				t.Fatalf("job = %+v", j)
			}
			if took := time.Since(began); took > 40*time.Second {
				t.Errorf("it took %s", took)
			}
		})
	}
}

func TestExportTriesAHungSlideOnceMore(t *testing.T) {
	shortStall(t)
	l := readyLibrary(t, map[string]string{"A.dc.html": goodBoard, "B.dc.html": hungBoard, "C.dc.html": goodBoard}, nil)
	file := filepath.Join(l.ProjectDir("demo"), "B.dc.html")
	var silences atomic.Int32
	l.cfg.Log = func(_, msg string, err error) {
		if !strings.Contains(msg, "no answer from the browser") {
			return
		}
		silences.Add(1)
		if err := os.WriteFile(file, []byte(goodBoard), 0o644); err != nil {
			t.Error(err)
		}
	}
	for _, f := range []DeckExportFormat{DeckExportPDF, DeckExportPNG, DeckExportPPTX} {
		if err := os.WriteFile(file, []byte(hungBoard), 0o644); err != nil {
			t.Fatal(err)
		}
		silences.Store(0)
		j, _ := exported(t, l, f, "")
		if j.State != DeckJobDone || silences.Load() != 1 {
			t.Errorf("%s: %d silences, job = %+v", f, silences.Load(), j)
		}
	}
}

func TestExportSaysThatTheBrowserDidNotStart(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	prev := libraryBase
	libraryBase = func(*Library) (string, error) { return "http://127.0.0.1:9", nil }
	t.Cleanup(func() { libraryBase = prev })
	l := testDeckLibrary(t)
	var starts atomic.Int32
	l.cfg.Log = func(_, msg string, _ error) {
		if strings.Contains(msg, "no answer from the browser") {
			starts.Add(1)
		}
	}
	exits := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(exits, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	noProgram := filepath.Join(t.TempDir(), "chrome")
	if err := os.WriteFile(noProgram, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, chrome := range []string{exits, noProgram} {
		l.cfg.Chrome = chrome
		for _, f := range []DeckExportFormat{DeckExportPDF, DeckExportPNG, DeckExportHTML, DeckExportPPTX} {
			starts.Store(0)
			j, _ := exported(t, l, f, "")
			if j.State != DeckJobFailed || j.Error == nil || !strings.Contains(*j.Error, "the browser did not start") || strings.Contains(*j.Error, "«One»") {
				t.Errorf("%s: job = %+v", f, j)
			}
			if starts.Load() != 2 {
				t.Errorf("%s: started %d times", f, starts.Load())
			}
		}
		_, err := l.drawBoards(t.Context(), DeckExportRun{}, "demo", map[string]Page{"p": {Title: "One", File: "One.dc.html"}},
			map[string][]int{"p": {0}}, t.TempDir(), 640, func(int) {})
		if err == nil || !strings.Contains(err.Error(), "the browser did not start") {
			t.Errorf("mp4: %v", err)
		}
	}
	l.thumbs().closeBrowser()
}

func TestExportGoesPastDialogsAndCrashes(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	shortStall(t)
	l := readyLibrary(t, map[string]string{"A.dc.html": `<!doctype html><html><body><h1>Asks</h1><script>
addEventListener('load',()=>setTimeout(()=>{alert('hello');if(confirm('sure?'))document.body.textContent='yes';prompt('name')},50))</script></body></html>`}, nil)
	for _, f := range []DeckExportFormat{DeckExportPDF, DeckExportPPTX} {
		if j, _ := exported(t, l, f, ""); j.State != DeckJobDone {
			t.Errorf("%s: a board with dialogs: job = %+v", f, j)
		}
	}
	// A page that crashes is an error at once, not a wait; a second crash names the slide.
	st := DeckExportRun{L: l, Artifact: "demo"}.stage(t.Context())
	defer st.close()
	tries := 0
	err := DeckExportRun{L: l}.slide(st, 3, 35, "Heavy", func(tab *deckTab) error {
		tries++
		tab.wait = time.Minute
		tab.s.br.cdp.post("Page.crash", nil, tab.session)
		_, err := tab.eval("new Promise(() => {})")
		return fmt.Errorf("Heavy: %w", err)
	})
	if err == nil || tries != 2 || !strings.Contains(err.Error(), "slide 4 of 35 «Heavy» crashes") {
		t.Errorf("after %d tries: %v", tries, err)
	}
}

// chromesOf counts the browsers a library has running: each has a profile folder of its own.
func chromesOf(t *testing.T, tmp string) []string {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(tmp, "test-design-check-*"))
	if err != nil {
		t.Fatal(err)
	}
	return left
}

func TestCanceledExportTakesItsBrowserAlong(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	l := readyLibrary(t, map[string]string{"A.dc.html": goodBoard, "B.dc.html": strings.Replace(readyPic, "%PIC%", "pic.png", 1)},
		map[string]time.Duration{"pic.png": time.Minute})
	j, err := l.StartDeckExport("demo", DeckExportPNG, "", false)
	if err != nil {
		t.Fatal(err)
	}
	var at DeckExportJob
	for deadline := time.Now().Add(30 * time.Second); at.Slide != 2 && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		at, _, _ = l.DeckExportJobOf("demo", j.ID)
	}
	if at.Slide != 2 || at.Slides != 2 || len(chromesOf(t, tmp)) != 1 {
		t.Fatalf("job = %+v, browsers %v", at, chromesOf(t, tmp))
	}
	began := time.Now()
	stopped, ok := l.CancelDeckExport("demo", j.ID)
	if !ok || stopped.State != DeckJobFailed || !stopped.Canceled || stopped.Error == nil {
		t.Fatalf("stopped = %+v", stopped)
	}
	// The next one is of the same format: it is a new export, not the stopped one, and does not wait.
	next, err := l.StartBoardExport("demo", DeckExportPNG, "", "A.dc.html", false)
	if err != nil {
		t.Fatal(err)
	}
	if done, _ := finished(t, l, next.ID); done.State != DeckJobDone || time.Since(began) > 20*time.Second {
		t.Errorf("after %s: %+v", time.Since(began), done)
	}
	waitDeckJobs(l)
	if left := chromesOf(t, tmp); len(left) != 0 {
		t.Errorf("browsers left: %v", left)
	}
	if files, _ := filepath.Glob(filepath.Join(l.ArtifactDir("demo"), DeckExportsDir, j.ID+"*")); len(files) != 0 {
		t.Errorf("the stopped export left %v", files)
	}
}

func TestCanceledExportsLeaveTheLine(t *testing.T) {
	l := testDeckLibrary(t)
	began := make(chan string, 4)
	fakeExporter(t, DeckExportMP4, DeckExporter{Ext: "mp4", Run: func(ctx context.Context, run DeckExportRun) error {
		if err := os.WriteFile(run.Out, []byte("half"), 0o644); err != nil {
			return err
		}
		began <- run.Rec
		if run.Rec == "last" {
			return nil
		}
		<-ctx.Done()
		if run.Rec == "late" {
			// The export was over the moment it was stopped: its file goes too.
			return nil
		}
		return ctx.Err()
	}})
	start := func(rec string) string {
		j, err := l.StartDeckExport("demo", DeckExportMP4, rec, false)
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	first := start("first")
	if rec := <-began; rec != "first" {
		t.Fatal(rec)
	}
	waiting, late, last := start("waiting"), start("late"), start("last")
	for _, id := range []string{waiting, first} {
		if j, ok := l.CancelDeckExport("demo", id); !ok || !j.Canceled {
			t.Fatalf("job = %+v", j)
		}
	}
	if rec := <-began; rec != "late" {
		t.Fatalf("%s ran after the first", rec)
	}
	l.CancelDeckExport("demo", late)
	if j := waitJob(t, l, "demo", last, DeckJobDone); j.Canceled {
		t.Errorf("job = %+v", j)
	}
	waitDeckJobs(l)
	if j, _ := l.CancelDeckExport("demo", last); j.State != DeckJobDone || j.Canceled {
		t.Errorf("a finished export was stopped: %+v", j)
	}
	files, _ := filepath.Glob(filepath.Join(l.ArtifactDir("demo"), DeckExportsDir, "*"))
	if len(files) != 1 || !strings.HasSuffix(files[0], last+".mp4") {
		t.Errorf("files = %v", files)
	}
	if _, ok := l.CancelDeckExport("demo", "nope"); ok {
		t.Error("an unknown export was stopped")
	}
}

func TestCancelRoutes(t *testing.T) {
	l := testDeckLibrary(t)
	fakeExporter(t, DeckExportHTML, DeckExporter{Ext: "html", Run: func(ctx context.Context, run DeckExportRun) error {
		run.at(4, 35)
		<-ctx.Done()
		return ctx.Err()
	}})
	a := &API{L: l, Session: func(*http.Request) bool { return true }, CLIToken: func(*http.Request) bool { return true },
		APIRefusal: func(*http.Request) (int, any, http.Header, bool) { return 0, nil, nil, false }}
	post := func(h func(*http.Request) Answer, body string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		ans := h(req)
		raw, _ := ans.Body.(json.RawMessage)
		return ans.Status, string(raw)
	}
	for name, h := range map[string]func(*http.Request) Answer{"page": a.DeckExport, "cli": a.CLIExport} {
		j, err := l.StartBoardExport("demo", DeckExportHTML, "", "One.dc.html", false)
		if err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if now, _, _ := l.DeckExportJobOf("demo", j.ID); now.Slides == 35 && now.Slide == 4 {
				break
			}
		}
		code, body := post(h, `{"artifact":"demo","project":"demo","job":"`+j.ID+`","cancel":true}`)
		if code != http.StatusOK || !strings.Contains(body, `"canceled":true`) || !strings.Contains(body, `"state":"failed"`) {
			t.Errorf("%s: %d %s", name, code, body)
		}
		if code, _ := post(h, `{"artifact":"demo","project":"demo","job":"nope","cancel":true}`); code != http.StatusNotFound {
			t.Errorf("%s: an unknown export: %d", name, code)
		}
	}
}

func TestCancelLeavesTheExportToThoseWhoStillWait(t *testing.T) {
	l := testDeckLibrary(t)
	fakeExporter(t, DeckExportHTML, DeckExporter{Ext: "html", Run: func(ctx context.Context, run DeckExportRun) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	a := &API{L: l, Session: func(*http.Request) bool { return true }, CLIToken: func(*http.Request) bool { return true },
		Person:     func(r *http.Request) string { return r.Header.Get("Test-Person") },
		APIRefusal: func(*http.Request) (int, any, http.Header, bool) { return 0, nil, nil, false }}
	page := func(person, fields string) DeckExportJob {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"artifact":"demo",`+fields+`}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Test-Person", person)
		var j DeckExportJob
		raw, _ := a.DeckExport(req).Body.(json.RawMessage)
		if err := json.Unmarshal(raw, &j); err != nil || j.ID == "" {
			t.Fatalf("%s: %v", raw, err)
		}
		return j
	}
	command := func(fields string) DeckExportJob {
		t.Helper()
		var got struct{ Job DeckExportJob }
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{"project":"demo",`+fields+`}`))
		req.Header.Set("Content-Type", "application/json")
		raw, _ := a.CLIExport(req).Body.(json.RawMessage)
		if err := json.Unmarshal(raw, &got); err != nil || got.Job.ID == "" {
			t.Fatalf("%s: %v", raw, err)
		}
		return got.Job
	}
	board := l.ReadArtifact("demo").Boards[0]
	ref := board.ID
	if ref == "" {
		ref = board.Path
	}
	start, startCLI := `"format":"html","board":"`+ref+`"`, `"format":"html","page":"One","waiter":"w1"`
	stop := func(j DeckExportJob) string { return `"cancel":true,"job":"` + j.ID + `"` }

	// Two people and a command wait for one job: it stops when the last of them needs it no more.
	first, second, third := page("a@x.io", start), page("b@x.io", start), command(startCLI)
	page("a@x.io", start) // a second page of the same person is the same person
	if second.ID != first.ID || third.ID != first.ID {
		t.Fatalf("jobs %s, %s, %s", first.ID, second.ID, third.ID)
	}
	if j := page("b@x.io", stop(first)); j.Canceled || j.State == DeckJobFailed {
		t.Fatalf("one of them stopped it for all: %+v", j)
	}
	if j := command(stop(first) + `,"waiter":"w1"`); j.Canceled {
		t.Fatalf("the command stopped it for the page: %+v", j)
	}
	if j := page("a@x.io", stop(first)); !j.Canceled || j.State != DeckJobFailed {
		t.Fatalf("the last one did not stop it: %+v", j)
	}

	// Whoever closed the page without a word is not waited for, one that still asks is.
	left := page("a@x.io", start)
	page("b@x.io", start)
	s := l.deckJobs()
	longAgo := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		j := s.jobs[jobKey("demo", left.ID)]
		for who := range j.waiters {
			j.waiters[who] = time.Now().Add(-2 * deckWaiterGone)
		}
	}
	longAgo()
	ask := httptest.NewRequest(http.MethodGet, "/x?artifact=demo&job="+left.ID, nil)
	ask.Header.Set("Test-Person", "a@x.io")
	a.DeckExport(ask)
	if j := page("b@x.io", stop(left)); j.Canceled {
		t.Fatalf("stopped under one who asks about it: %+v", j)
	}
	page("b@x.io", start)
	longAgo()
	if j := page("b@x.io", stop(left)); !j.Canceled {
		t.Fatalf("it runs for one who is gone: %+v", j)
	}

	// A command told to stop an export by its name stops it, whoever waits.
	if j := command(stop(page("a@x.io", start))); !j.Canceled {
		t.Fatalf("--cancel did not stop it: %+v", j)
	}
}

func TestStoppedFFmpegIsGoneAtOnce(t *testing.T) {
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	began := time.Now()
	if err := runFFmpeg(ctx, sleep, t.TempDir(), []string{"60"}, 1000, func(float64) {}); !errors.Is(err, context.Canceled) || time.Since(began) > 10*time.Second {
		t.Errorf("after %s: %v", time.Since(began), err)
	}
}

func TestPPTXOfTooMuchMotionIsShownAtOnce(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	prev := deckTracksWait
	deckTracksWait = 0
	defer func() { deckTracksWait = prev }()
	var board strings.Builder
	board.WriteString(layersHead + `<style>@keyframes in{from{opacity:0;transform:translateY(20px)}}@media (prefers-reduced-motion:no-preference){.k{animation:in 400ms both}}</style>`)
	for i := range 80 {
		fmt.Fprintf(&board, `<div class="a k" style="left:%dpx;top:40px;width:20px;height:20px;background:#f00;animation-delay:%dms">c</div>`, 22*i, i*7)
	}
	board.WriteString(`</body></html>`)
	l := readyLibrary(t, map[string]string{"A.dc.html": board.String()}, nil)
	j, _ := exported(t, l, DeckExportPPTX, "")
	if j.State != DeckJobDone || !strings.Contains(j.Note, "shown at once: «A»") {
		t.Errorf("job = %+v", j)
	}
}
