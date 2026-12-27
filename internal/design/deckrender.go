package design

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// What the static exports (PDF, PNG, PPTX, HTML) share: the deck's slides in order with their notes, and a browser
// of this machine that opens one slide per tab at the slide's own size. The exports run one at a time (deckjobs.go),
// each with a browser of its own that goes with the job.

const (
	deckDefaultW = 1920
	deckDefaultH = 1080
	// deckLoadWait is how long a slide may take to load; deckSettle lets its fonts and first frame land.
	deckLoadWait = 25 * time.Second
	deckSettle   = 900 * time.Millisecond
	// deckLongCall bounds the calls that take long on a big deck (printing every slide).
	deckLongCall = 4 * time.Minute
)

// deckSlideSrc is a slide to export: its board and its speaker notes.
type deckSlideSrc struct {
	ID    string
	Title string
	Path  string
	W, H  int
	Notes string
	// Fluid is a board without a size of its own (a site's page): as tall as what it shows, measured in the browser.
	Fluid bool
}

// deckSlides are the slides of a deck in the order of its pages, with the notes written for them.
func (l *Library) deckSlides(artifact string) ([]deckSlideSrc, error) {
	a := l.ReadArtifact(artifact)
	if a == nil {
		return nil, errors.New(locale.Pick("The design is gone", "Макета больше нет"))
	}
	out := make([]deckSlideSrc, 0, len(a.Boards))
	for _, b := range a.Boards {
		s := deckSlideSrc{ID: b.ID, Title: b.Title, Path: b.Path, W: deckDefaultW, H: deckDefaultH, Fluid: true}
		if b.W != nil && b.H != nil && *b.W > 0 && *b.H > 0 {
			s.W, s.H, s.Fluid = *b.W, *b.H, false
		}
		if deckIDRe.MatchString(b.ID) {
			if raw, err := os.ReadFile(filepath.Join(l.ArtifactDir(artifact), DeckNotesDir, b.ID+".md")); err == nil {
				s.Notes = strings.TrimSpace(string(raw))
			}
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, errors.New(locale.Pick("The deck has no slides yet", "В презентации пока нет слайдов"))
	}
	return out, nil
}

// runSlides are the slides an export makes: every one, or the one board it was asked for.
func (l *Library) runSlides(run DeckExportRun) ([]deckSlideSrc, error) {
	slides, err := l.deckSlides(run.Artifact)
	if err != nil || run.Board == "" {
		return slides, err
	}
	for _, sl := range slides {
		if sl.ID == run.Board || sl.Path == run.Board {
			return []deckSlideSrc{sl}, nil
		}
	}
	return nil, errors.New(locale.Pick("The board is gone", "Этой доски больше нет"))
}

// hasBoard: the project has a board of this id or path (what the site view names its pages by).
func (l *Library) hasBoard(artifact, board string) bool {
	a := l.ReadArtifact(artifact)
	if a == nil || board == "" {
		return false
	}
	for _, b := range a.Boards {
		if b.ID == board || b.Path == board {
			return true
		}
	}
	return false
}

// deckFluidMax bounds a measured page: Chrome prints a page at most 200 inches tall.
const deckFluidMax = 19000

const deckPageHeight = `Math.max(document.documentElement.scrollHeight, document.body ? document.body.scrollHeight : 0)`

// sendLong is send with a wait of its own: printing a deck takes longer than the 15 s of an ordinary call.
func (p *cdpPipe) sendLong(method string, params map[string]any, session string, wait time.Duration) (map[string]any, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("CDP closed: " + method)
	}
	id := p.nextID
	p.nextID++
	ch := make(chan cdpReply, 1)
	p.pending[id] = pendingCall{method: method, ch: ch}
	if params == nil {
		params = map[string]any{}
	}
	msg := map[string]any{"id": id, "method": method, "params": params}
	if session != "" {
		msg["sessionId"] = session
	}
	b, _ := json.Marshal(msg)
	_, err := p.in.Write(append(b, 0))
	p.mu.Unlock()
	if err != nil {
		p.close(err)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case r := <-ch:
		return r.result, r.err
	case <-t.C:
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", errCDPTimeout, method)
	}
}

// deckShooter is the browser of one export.
type deckShooter struct {
	l        *Library
	br       *browser
	base     string
	artifact string
}

// errNoChrome is the reason a job gives on a machine without a browser.
func errNoChrome() error {
	return errors.New(locale.Pick("Chrome is not installed on this machine: install google-chrome or set RUNTIME_DESIGN_CHROME",
		"На машине нет Chrome: поставьте google-chrome или задайте RUNTIME_DESIGN_CHROME"))
}

// exportShooter is newDeckShooter for a job: when the job is stopped its browser goes at once, so that no call to it is
// waited out. done closes the browser.
func (l *Library) exportShooter(ctx context.Context, artifact string) (sh *deckShooter, done func(), err error) {
	if sh, err = l.newDeckShooter(artifact); err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { sh.br.cdp.close(context.Cause(ctx)) })
	return sh, func() { stop(); sh.close() }, nil
}

func (l *Library) newDeckShooter(artifact string) (*deckShooter, error) {
	bin := l.findChrome()
	if bin == "" {
		return nil, errNoChrome()
	}
	base, err := libraryBase(l)
	if err != nil {
		return nil, err
	}
	br, err := l.launchBrowser(bin)
	if err != nil {
		return nil, err
	}
	return &deckShooter{l: l, br: br, base: base, artifact: artifact}, nil
}

func (s *deckShooter) close() { s.br.close() }

// url is where a slide's board is served.
func (s *deckShooter) url(sl deckSlideSrc) string { return s.base + BoardHref(s.artifact, sl.Path) }

// deckTab is one tab of the export's browser.
type deckTab struct {
	s       *deckShooter
	target  string
	session string
	// lossless: a video's frames are PNGs (a final render), not JPEGs.
	lossless bool
	// framed: boards are shown in a frame, the way the deck's player shows them (deckpptx_motion.go).
	framed bool
	// net follows what the tab loads, once it is watched (decksettle.go).
	net *deckNet
}

func (s *deckShooter) tab() (*deckTab, error) {
	t, err := s.br.cdp.send("Target.createTarget", map[string]any{"url": "about:blank"}, "")
	if err != nil {
		return nil, err
	}
	target, _ := t["targetId"].(string)
	a, err := s.br.cdp.send("Target.attachToTarget", map[string]any{"targetId": target, "flatten": true}, "")
	if err != nil {
		return nil, err
	}
	session, _ := a["sessionId"].(string)
	tab := &deckTab{s: s, target: target, session: session}
	for _, d := range []string{"Page", "Runtime"} {
		if _, err := tab.call(d+".enable", nil); err != nil {
			tab.close()
			return nil, err
		}
	}
	return tab, nil
}

func (t *deckTab) close() {
	_, _ = t.s.br.cdp.send("Target.closeTarget", map[string]any{"targetId": t.target}, "")
}

func (t *deckTab) call(method string, params map[string]any) (map[string]any, error) {
	return t.s.br.cdp.send(method, params, t.session)
}

func (t *deckTab) callLong(method string, params map[string]any) (map[string]any, error) {
	return t.s.br.cdp.sendLong(method, params, t.session, deckLongCall)
}

// eval runs a script of ours in the page through the browser's DevTools protocol (Runtime.evaluate, not JavaScript's
// eval; the scripts are constants of this package or built from numbers). A promise is awaited and gives back its value; a thrown error is an error.
func (t *deckTab) eval(expr string) (any, error) {
	if t.framed {
		expr = fmt.Sprintf(deckInFrame, jsString(expr), deckFrameWait.Milliseconds())
	}
	return t.evalPage(expr)
}

// deckFrameWait is how long a script in a player's frame may take.
var deckFrameWait = 30 * time.Second

// deckInFrame runs a script in the board of a player's frame. A promise of a board that is opened anew never comes to
// its end: that is an error at once, not a wait.
const deckInFrame = `(() => {
  const w = document.querySelector('iframe').contentWindow, v = w.eval(%s);
  if (!(v instanceof w.Promise)) return v;
  // Each shot asks the board several questions. Release the timer and listener as soon as
  // any answer wins, including timeouts and navigation away from the original frame.
  let timer, gone;
  return Promise.race([v, new Promise((_, no) => {
    gone = () => no(new Error('the board was opened anew'));
    w.addEventListener('pagehide', gone, { once: true });
    timer = setTimeout(() => no(new Error('the board does not answer')), %d);
  })]).finally(() => {
    clearTimeout(timer);
    try { w.removeEventListener('pagehide', gone); } catch (_) {}
  });
})()`

// evalPage runs a script in the tab's own page, also when a board is in a frame of it.
func (t *deckTab) evalPage(expr string) (any, error) {
	r, err := t.s.br.cdp.sendLong("Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true},
		t.session, deckLongCall)
	if err != nil {
		return nil, err
	}
	if ex, ok := r["exceptionDetails"].(map[string]any); ok {
		msg, _ := ex["text"].(string)
		if e, ok := ex["exception"].(map[string]any); ok {
			if d, ok := e["description"].(string); ok {
				msg = d
			}
		}
		return nil, errors.New(line(msg))
	}
	res, _ := r["result"].(map[string]any)
	return res["value"], nil
}

// navigate loads a page and waits for its load event.
func (t *deckTab) navigate(url string) error {
	loaded := make(chan struct{})
	var once sync.Once
	stop := t.s.br.cdp.on(func(ev cdpEvent) {
		if ev.SessionID == t.session && ev.Method == "Page.loadEventFired" {
			once.Do(func() { close(loaded) })
		}
	})
	defer stop()
	if _, err := t.call("Page.navigate", map[string]any{"url": url}); err != nil {
		return err
	}
	select {
	case <-loaded:
	case <-time.After(deckLoadWait):
	}
	return nil
}

// view sets the size of the tab and the scale of its pixels. Motion is reduced so that a slide that fades in is shown
// as it ends up; a printed page keeps the look of the screen, not the rules a board has for paper.
func (t *deckTab) view(w, h int, scale float64) error {
	if _, err := t.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": w, "height": h, "deviceScaleFactor": scale, "mobile": false}); err != nil {
		return err
	}
	_, err := t.call("Emulation.setEmulatedMedia", map[string]any{"media": "screen", "features": []map[string]any{{"name": "prefers-reduced-motion", "value": "reduce"}}})
	return err
}

// The slide's preview and a recording's stills need the first decoded frame of each clip,
// not the instant an autoplay happened to reach during layout. Wait concurrently and release
// listeners on every path, including a stalled source. This only runs in an export tab.
const deckFirstFrames = `(async (videos) => {
  await Promise.all(videos.map((el) => new Promise((ok) => {
    const done = () => {
      clearTimeout(timer);
      el.removeEventListener('loadeddata', ready);
      el.removeEventListener('seeked', done);
      el.removeEventListener('error', done);
      ok();
    };
    const ready = () => {
      el.pause();
      if (el.currentTime > 0 && Number.isFinite(el.duration)) {
        try { el.currentTime = 0; } catch (_) {}
      }
      if (!el.seeking) done();
    };
    const timer = setTimeout(done, 2500);
    el.addEventListener('seeked', done);
    el.addEventListener('error', done);
    el.pause();
    if (el.error) return done();
    if (el.readyState >= 2) return ready();
    el.addEventListener('loadeddata', ready, { once: true });
    if (el.networkState !== el.NETWORK_LOADING) {
      try { el.preload = 'auto'; el.load(); } catch (_) { done(); }
    }
  })));
  return true;
})`

const deckReady = `(async () => {
  document.querySelectorAll('[data-tk-library-bar]').forEach((n) => n.remove());
  if (document.fonts && document.fonts.ready) await document.fonts.ready;
  return true;
})()`

// open shows a slide in the tab at its own size, whole: with its fonts, pictures and components, and without the
// library's bar. It gives back what the slide lacks for good.
func (t *deckTab) open(ctx context.Context, sl deckSlideSrc, scale float64) ([]string, error) {
	if err := t.view(sl.W, sl.H, scale); err != nil {
		return nil, err
	}
	if err := t.watch(); err != nil {
		return nil, err
	}
	t.net.reset()
	if t.framed {
		if err := t.place(t.s.url(sl)); err != nil {
			return nil, err
		}
		lacks, err := t.settle(ctx, deckPlayerWindow)
		if err != nil {
			return nil, err
		}
		return lacks, t.tell("{type:'tk:deck',on:true,mode:'show'}")
	}
	if err := t.visit(t.s.url(sl)); err != nil {
		return nil, err
	}
	return t.settle(ctx, "[window]")
}

// show is open for an export: the job is told what the slide lacks, and a failure names the slide. A fluid board is
// shown as tall as its page (never shorter than it was), so that nothing of it is cut.
func (r DeckExportRun) show(ctx context.Context, t *deckTab, sl *deckSlideSrc, scale float64) error {
	lacks, err := t.open(ctx, *sl, scale)
	if err != nil {
		return fmt.Errorf("%s: %w", sl.Title, err)
	}
	if sl.Fluid {
		v, err := t.eval(deckPageHeight)
		if err != nil {
			return fmt.Errorf("%s: %w", sl.Title, err)
		}
		if h, _ := v.(float64); int(h) > sl.H {
			sl.H = min(int(h), deckFluidMax)
			// A picture of a long page is not sharper than Chrome can make it.
			if err := t.view(sl.W, sl.H, min(scale, max(1, float64(pageViewMaxPx)/float64(sl.H)))); err != nil {
				return err
			}
			in := "[window]"
			if t.framed {
				in = deckPlayerWindow
			}
			if lacks, err = t.settle(ctx, in); err != nil {
				return fmt.Errorf("%s: %w", sl.Title, err)
			}
		}
	}
	r.lacking(sl.Title, t.net.missing(), lacks)
	return nil
}

// png is a picture of the tab (the whole viewport).
func (t *deckTab) png() ([]byte, error) { return t.picture(map[string]any{"format": "png"}) }

// quickPNG is a picture to look at and throw away: the same points, packed worse and sooner.
func (t *deckTab) quickPNG() ([]byte, error) {
	return t.picture(map[string]any{"format": "png", "optimizeForSpeed": true})
}

func (t *deckTab) picture(how map[string]any) ([]byte, error) {
	r, err := t.callLong("Page.captureScreenshot", how)
	if err != nil {
		return nil, err
	}
	data, _ := r["data"].(string)
	if data == "" {
		return nil, errors.New("the browser gave no picture")
	}
	return base64.StdEncoding.DecodeString(data)
}

// deckScale is the scale of pixels that makes a slide w px wide at least 1920 px in a picture (at most 3).
func deckScale(w int) float64 {
	if w <= 0 {
		return 1
	}
	s := float64(deckDefaultW) / float64(w)
	if s < 1 {
		return 1
	}
	if s > 3 {
		return 3
	}
	return s
}

// jsString is a Go string as a JavaScript string literal.
func jsString(s string) string {
	b, _ := json.Marshal(s)
	// U+2028 and U+2029 end a line in older JavaScript; JSON allows them inside a string.
	return strings.NewReplacer(" ", ` `, " ", ` `).Replace(string(b))
}

func sleepSettle() { time.Sleep(deckSettle) }
