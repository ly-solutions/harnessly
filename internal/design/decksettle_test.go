package design

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// readyLibrary is a library with one project of the given boards, served by a server that may be slow with some files
// and lack others.
func readyLibrary(t *testing.T, boards map[string]string, slow map[string]time.Duration) *Library {
	t.Helper()
	if testing.Short() {
		t.Skip("drives a browser")
	}
	l := testDeckLibrary(t)
	if l.findChrome() == "" {
		t.Skip("no browser on this machine")
	}
	project := l.ProjectDir("demo")
	if err := os.Remove(filepath.Join(project, "One.dc.html")); err != nil {
		t.Fatal(err)
	}
	for name, src := range boards {
		if err := os.WriteFile(filepath.Join(project, name), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "pic.png"), tinyPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__lib/events" {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		ref, file, ok := ParsePagePath(r.URL.Path)
		if !ok {
			http.NotFound(w, r)
			return
		}
		select {
		case <-time.After(slow[filepath.Base(file)]):
		case <-r.Context().Done():
			return
		}
		real := l.ResolveProjectFile(ref, strings.Split(file, "/"))
		if real == "" {
			http.NotFound(w, r)
			return
		}
		// Every load is as slow as the first: a warm cache would hide an export that does not wait.
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, real)
	}))
	prev := libraryBase
	libraryBase = func(*Library) (string, error) { return srv.URL, nil }
	t.Cleanup(func() {
		waitDeckJobs(l)
		libraryBase = prev
		srv.CloseClientConnections()
		srv.Close()
	})
	return l
}

// exported runs an export to its end.
func exported(t *testing.T, l *Library, f DeckExportFormat, board string) (DeckExportJob, []byte) {
	t.Helper()
	j, err := l.StartBoardExport("demo", f, "", board, false)
	if err != nil {
		t.Fatal(err)
	}
	return finished(t, l, j.ID)
}

func finished(t *testing.T, l *Library, id string) (DeckExportJob, []byte) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		j, p, _ := l.DeckExportJobOf("demo", id)
		switch j.State {
		case DeckJobDone:
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			return j, raw
		case DeckJobFailed:
			if _, err := os.Stat(p); err == nil {
				t.Error("a failed export left a file")
			}
			return j, nil
		}
	}
	t.Fatal("the export did not finish")
	return DeckExportJob{}, nil
}

const readyPic = `<!doctype html><html><head><style>html,body{margin:0}</style></head><body><h1>Slide</h1><img src="%PIC%" width="300" height="300"></body></html>`

func TestPDFWaitsForItsBoards(t *testing.T) {
	// The boards themselves come late, as they do on a busy machine: a frame's empty first document must not be taken
	// for a loaded board. The picture comes later still.
	l := readyLibrary(t, map[string]string{
		"A.dc.html": strings.Replace(readyPic, "%PIC%", "slow.png", 1),
		"B.dc.html": strings.Replace(readyPic, "%PIC%", "slow.png?b", 1),
	}, map[string]time.Duration{"A.dc.html": time.Second, "B.dc.html": time.Second, "slow.png": 1500 * time.Millisecond})
	if err := os.WriteFile(filepath.Join(l.ProjectDir("demo"), "slow.png"), tinyPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	j, pdf := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobDone || j.Note != "" {
		t.Fatalf("job = %+v", j)
	}
	if n := deckPDFPages(pdf); n != 2 {
		t.Errorf("%d pages", n)
	}
	if n := len(fidelityImage.FindAll(pdf, -1)); n < 1 {
		t.Error("the PDF was printed before its picture came")
	}
}

func TestPDFOfABoardThatIsSlowToRead(t *testing.T) {
	// The script stops the reading of the first board, on whose page the print page is built.
	l := readyLibrary(t, map[string]string{
		"A.dc.html": `<!doctype html><html><head><script src="late.js"></script></head><body><h1>A</h1></body></html>`,
		"B.dc.html": strings.Replace(readyPic, "%PIC%", "pic.png", 1),
		"late.js":   "",
	}, map[string]time.Duration{"late.js": time.Second})
	j, pdf := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobDone || deckPDFPages(pdf) != 2 {
		t.Fatalf("job = %+v", j)
	}
}

func TestPDFOfBoardsThatListenForChanges(t *testing.T) {
	prev := deckLoadMax
	deckLoadMax = 8 * time.Second
	defer func() { deckLoadMax = prev }()
	boards := map[string]string{}
	for i := range 9 {
		boards[string(rune('A'+i))+".dc.html"] = `<!doctype html><html><head><script>new EventSource('/__lib/events?a=demo')</script></head><body><img src="pic.png?` +
			string(rune('A'+i)) + `" width="300"></body></html>`
	}
	l := readyLibrary(t, boards, nil)
	j, pdf := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobDone || j.Note != "" || deckPDFPages(pdf) != len(boards) {
		t.Fatalf("job = %+v", j)
	}
}

func TestPDFLosesNoPage(t *testing.T) {
	t.Setenv("RUNTIME_LOCALE", "en")
	// The second board empties itself for paper; the third is only a colour, which is all it has to show.
	l := readyLibrary(t, map[string]string{
		"A.dc.html": `<!doctype html><html><body><h1>One</h1></body></html>`,
		"B.dc.html": `<!doctype html><html><body><h1>Two</h1><script>addEventListener('beforeprint',()=>{document.body.style.visibility='hidden'});
addEventListener('afterprint',()=>{document.body.style.visibility=''})</script></body></html>`,
		"C.dc.html": `<!doctype html><html><body style="background:#0a0"></body></html>`}, nil)
	j, pdf := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobDone || deckPDFPages(pdf) != 3 {
		t.Fatalf("job = %+v, %d pages", j, deckPDFPages(pdf))
	}
	if !strings.Contains(j.Note, "as pictures") {
		t.Errorf("nobody is told that the text is a picture: note = %q", j.Note)
	}
	if got := deckPDFBlanks(pdf); slices.Contains(got, 0) || slices.Contains(got, 1) {
		t.Errorf("empty pages %v", got)
	}
}

func TestDeckNoteSaysAThingOnce(t *testing.T) {
	var lacks []deckLacks
	for _, title := range []string{"A", "B", "B", "C", "D", "E"} {
		lacks = addLack(lacks, title, "logo.png")
	}
	lacks = addLack(lacks, "B", "photo.jpg")
	got := deckNote(lacks, []string{"one more thing"})
	for _, want := range []string{"logo.png («A», «B», «C», «D», …); ", "photo.jpg («B»); one more thing"} {
		if !strings.Contains(got, want) {
			t.Errorf("note = %q, want %q in it", got, want)
		}
	}
}

func TestDeckFailureIsForAPerson(t *testing.T) {
	if got := deckFailure(errors.New("A: CDP closed: Page.printToPDF")); strings.Contains(got, "CDP") {
		t.Errorf("failure = %q", got)
	}
	if got := deckFailure(errors.New("no space left")); got != "no space left" {
		t.Errorf("failure = %q", got)
	}
}

func TestMP4WaitsForItsBoards(t *testing.T) {
	// The words come from a script that is asked for only once the page has loaded.
	l := readyLibrary(t, map[string]string{"A.dc.html": `<!doctype html><html><body style="margin:0"><h1>A</h1><img src="none.png">
<div class="sc-placeholder"></div><script>addEventListener('load',()=>{const s=document.createElement('script');s.src='late.js';document.body.append(s)})</script></body></html>`,
		"late.js": `document.querySelector('.sc-placeholder').outerHTML='<div style="position:absolute;inset:0;background:#f00"></div>'`},
		map[string]time.Duration{"late.js": 3 * time.Second})
	defer l.thumbs().closeBrowser()
	dir := t.TempDir()
	note := ""
	files, err := l.drawBoards(t.Context(), DeckExportRun{Lacks: func(title, what string) { note += title + ": " + what }}, "demo",
		map[string]Page{"p": {ID: "p", Title: "A", File: "A.dc.html"}}, map[string][]int{"p": {0}}, dir, 960, func(int) {})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(files["p/0"])
	if err != nil {
		t.Fatal(err)
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if r, g, _, _ := im.At(480, 270).RGBA(); r>>8 != 255 || g != 0 {
		t.Error("the picture was taken before the board was ready")
	}
	if note != "A: none.png" {
		t.Errorf("note = %q", note)
	}
}

func TestPDFOfManyVideos(t *testing.T) {
	ff := DeckFFmpeg()
	if ff == "" {
		t.Skip("no ffmpeg on this machine")
	}
	// More videos than a browser has connections, each too long to be taken whole: they must not leave the boards after
	// them nothing to load by.
	prev := deckLoadMax
	deckLoadMax = 12 * time.Second
	defer func() { deckLoadMax = prev }()
	boards := map[string]string{}
	for i := range 9 {
		name := string(rune('A' + i))
		boards[name+".dc.html"] = `<!doctype html><html><body><h1>` + name + `</h1><video src="clip.mp4?` + name +
			`" autoplay muted loop width="640" height="360"></video><img src="pic.png?` + name + `" width="50"></body></html>`
	}
	l := readyLibrary(t, boards, nil)
	clip := filepath.Join(l.ProjectDir("demo"), "clip.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=640x360:r=25:d=40,noise=alls=100:allf=t", "-c:v", "libx264",
		"-preset", "ultrafast", "-b:v", "12M", "-minrate", "12M", "-maxrate", "12M", "-bufsize", "12M", "-pix_fmt", "yuv420p", "-movflags", "+faststart", clip).CombinedOutput(); err != nil {
		t.Skipf("no clip: %v %s", err, out)
	}
	j, pdf := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobDone || j.Note != "" {
		if j.Error != nil {
			t.Error(*j.Error)
		}
		t.Fatalf("job = %+v", j)
	}
	if n := deckPDFPages(pdf); n != len(boards) {
		t.Errorf("%d pages", n)
	}
	if n := len(fidelityImage.FindAll(pdf, -1)); n < len(boards) {
		t.Errorf("%d pictures: a video left nothing in its place", n)
	}
}

func TestPDFLooksLikeTheScreen(t *testing.T) {
	l := readyLibrary(t, map[string]string{
		"A.dc.html": strings.Replace(strings.Replace(readyPic, "%PIC%", "pic.png", 1), "</style>", "@media print{img{display:none}}</style>", 1),
	}, nil)
	if _, pdf := exported(t, l, DeckExportPDF, ""); len(fidelityImage.FindAll(pdf, -1)) < 1 {
		t.Error("the board was printed by its rules for paper")
	}
}

func TestExportSaysWhatIsMissing(t *testing.T) {
	l := readyLibrary(t, map[string]string{"Обложка.dc.html": strings.Replace(readyPic, "%PIC%", "gone.png", 1)}, nil)
	for _, f := range []DeckExportFormat{DeckExportPDF, DeckExportPNG} {
		j, _ := exported(t, l, f, "")
		if j.State != DeckJobDone || !strings.Contains(j.Note, "gone.png") || !strings.Contains(j.Note, "Обложка") {
			t.Errorf("%s: job = %+v", f, j)
		}
	}
}

func TestExportRefusesHalfABoard(t *testing.T) {
	prev := deckLoadMax
	deckLoadMax = 2 * time.Second
	defer func() { deckLoadMax = prev }()
	l := readyLibrary(t, map[string]string{"Обложка.dc.html": strings.Replace(readyPic, "%PIC%", "pic.png", 1)},
		map[string]time.Duration{"pic.png": time.Minute})
	j, _ := exported(t, l, DeckExportPDF, "")
	if j.State != DeckJobFailed || j.Error == nil || !strings.Contains(*j.Error, "pic.png") || !strings.Contains(*j.Error, "Обложка") {
		t.Errorf("job = %+v", j)
	}
}

func TestExportStopsWhenItsJobDoes(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": strings.Replace(readyPic, "%PIC%", "pic.png", 1)},
		map[string]time.Duration{"pic.png": time.Minute})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out := filepath.Join(t.TempDir(), "out.pdf")
	began := time.Now()
	err := runDeckPDF(ctx, DeckExportRun{L: l, Artifact: "demo", Out: out, Progress: func(float64) {}})
	if err == nil || time.Since(began) > 15*time.Second {
		t.Errorf("err = %v after %v", err, time.Since(began))
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a stopped export left a file")
	}
}

func TestTwoExportsAtOnce(t *testing.T) {
	l := readyLibrary(t, map[string]string{"Первый слайд.dc.html": strings.Replace(readyPic, "%PIC%", "pic.png", 1)}, nil)
	a, err := l.StartDeckExport("demo", DeckExportPDF, "", false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.StartDeckExport("demo", DeckExportPNG, "", false)
	if err != nil {
		t.Fatal(err)
	}
	ja, pdf := finished(t, l, a.ID)
	jb, pics := finished(t, l, b.ID)
	if ja.State != DeckJobDone || jb.State != DeckJobDone || deckPDFPages(pdf) != 1 {
		t.Fatalf("jobs = %+v, %+v", ja, jb)
	}
	if _, ok := unzipAll(t, pics)["01-первый-слайд.png"]; !ok {
		t.Error("the picture is not named after its slide")
	}
}

func TestLongPageIsWhole(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": `<!doctype html><style>html,body{margin:0}</style><div style="height:2400px;background:linear-gradient(red,blue)"></div>`}, nil)
	_, pics := exported(t, l, DeckExportPNG, "")
	for name, raw := range unzipAll(t, pics) {
		im, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if im.Bounds().Dy() != 2400 {
			t.Errorf("%s is %v: the page was cut", name, im.Bounds())
		}
	}
	if _, page := exported(t, l, DeckExportHTML, ""); !bytes.Contains(page, []byte(`data-long data-w="1920" data-h="2400"`)) {
		t.Error("the page was cut in the HTML")
	}
}

func TestHTMLPlaysTheVideosOfTheSlideInSight(t *testing.T) {
	ff := DeckFFmpeg()
	if ff == "" {
		t.Skip("no ffmpeg on this machine")
	}
	board := `<!doctype html><html><body><video src="clip.mp4" autoplay muted loop width="320" height="180"></video></body></html>`
	l := readyLibrary(t, map[string]string{"A.dc.html": board, "B.dc.html": board}, nil)
	clip := filepath.Join(l.ProjectDir("demo"), "clip.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=s=320x180:r=25:d=20", "-c:v", "libx264", "-preset", "ultrafast",
		"-pix_fmt", "yuv420p", "-movflags", "+faststart", clip).CombinedOutput(); err != nil {
		t.Skipf("no clip: %v %s", err, out)
	}
	_, raw := exported(t, l, DeckExportHTML, "")
	file := filepath.Join(t.TempDir(), "deck.html")
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sh, err := l.newDeckShooter("demo")
	if err != nil {
		t.Fatal(err)
	}
	defer sh.close()
	tab, err := sh.tab()
	if err != nil {
		t.Fatal(err)
	}
	if err := tab.visit("file://" + file); err != nil {
		t.Fatal(err)
	}
	playing := `[...document.querySelectorAll('.f')].map((f) => { const v = f.contentDocument && f.contentDocument.querySelector('video');
		return v && !v.paused && v.currentTime > 0 ? 'plays' : 'waits'; }).join()`
	shows := func(want string) {
		t.Helper()
		var got any
		for range 100 {
			if got, _ = tab.eval(playing); got == want {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Errorf("videos: %v, want %s", got, want)
	}
	shows("plays,waits")
	if _, err := tab.eval(`document.getElementById('x').click()`); err != nil {
		t.Fatal(err)
	}
	shows("waits,plays")
}

func TestHTMLKeepsWhatTheBoardShows(t *testing.T) {
	fonts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Content-Type", "text/css")
		_, _ = w.Write([]byte(`.far{letter-spacing:7px}`))
	}))
	defer fonts.Close()
	l := readyLibrary(t, map[string]string{"A.dc.html": `<!doctype html><html><head><link rel="stylesheet" href="` + fonts.URL + `/css2">
<style>video{width:200px;height:100px;object-fit:cover;position:absolute;left:33px;top:44px}</style></head><body>
<p class="far">Text</p><video poster="pic.png"></video><a href="https://example.com/out">out</a>
<iframe srcdoc="<p>inside the frame</p><script>evil()</script>" onload="evil()"></iframe></body></html>`}, nil)
	j, raw := exported(t, l, DeckExportHTML, "")
	page := strings.NewReplacer("&amp;", "&", "&quot;", `"`, "&lt;", "<", "&gt;", ">").Replace(string(raw))
	page = strings.NewReplacer("&amp;", "&", "&quot;", `"`, "&lt;", "<", "&gt;", ">").Replace(page)
	if j.State != DeckJobDone || j.Note != "" {
		t.Fatalf("job = %+v", j)
	}
	for what, want := range map[string]string{
		"the rules of another host's stylesheet": "letter-spacing: 7px",
		"the place of the video":                 "width:200px;height:100px",
		"the frame inside the board":             "inside the frame",
		"the link out":                           "https%3A%2F%2Fexample.com%2Fout",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the file lost %s", what)
		}
	}
	if strings.Contains(page, "evil()") {
		t.Error("a script of the inner frame stayed")
	}
}
