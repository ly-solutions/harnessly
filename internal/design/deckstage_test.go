package design

import (
	"context"
	"errors"
	"fmt"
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
