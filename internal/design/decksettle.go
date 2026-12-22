package design

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// When a board may be exported: its page has loaded, nothing of it is still on the way, its fonts, pictures and
// components are in, and it has stopped growing. An export that does not wait for this hands over half a board. What
// never comes is told to the person: a file of the project that does not load in time stops the export, a thing the
// board itself lacks (a picture that is not there) is a note beside the finished file.

const (
	deckSettleEvery = 100 * time.Millisecond
	// deckSettleQuiet is how long a ready board must stay the same; deckSettleGrow bounds the wait for a board that
	// never does (a clock, a ticker).
	deckSettleQuiet = 500 * time.Millisecond
	deckSettleGrow  = 3 * time.Second
	// deckSettleStuck is how long a board may lack something while nothing is on its way: it will not come.
	deckSettleStuck = 5 * time.Second
	// deckNotesMax is how many things a job's note names.
	deckNotesMax = 4
)

// deckLoadMax is how long a board may take to be ready.
var deckLoadMax = 45 * time.Second

// deckRequest is a file a board asked for.
type deckRequest struct{ url, doc, kind string }

// deckNet follows what the pages of a tab load.
type deckNet struct {
	mu     sync.Mutex
	open   map[string]deckRequest
	failed []deckRequest
}

// deckNetKinds are the kinds of files a board is waited for. A video plays while it loads; a stream never ends.
var deckNetKinds = map[string]bool{"Document": true, "Stylesheet": true, "Image": true, "Font": true, "Script": true, "XHR": true, "Fetch": true}

func (n *deckNet) event(ev cdpEvent) {
	id, _ := ev.Params["requestId"].(string)
	n.mu.Lock()
	defer n.mu.Unlock()
	switch ev.Method {
	case "Network.requestWillBeSent":
		req, _ := ev.Params["request"].(map[string]any)
		u, _ := req["url"].(string)
		kind, _ := ev.Params["type"].(string)
		doc, _ := ev.Params["documentURL"].(string)
		if !deckNetKinds[kind] || !strings.HasPrefix(u, "http") || strings.Contains(u, "/__lib/") {
			return
		}
		n.open[id] = deckRequest{url: u, doc: doc, kind: kind}
	case "Network.responseReceived":
		resp, _ := ev.Params["response"].(map[string]any)
		if status, _ := resp["status"].(float64); status >= 400 {
			n.fail(id)
		}
	case "Network.loadingFinished":
		delete(n.open, id)
	case "Network.loadingFailed":
		if ev.Params["canceled"] == true {
			delete(n.open, id)
			return
		}
		n.fail(id)
	}
}

// fail notes a file that did not come; the lock is held.
func (n *deckNet) fail(id string) {
	r, ok := n.open[id]
	delete(n.open, id)
	if ok && !strings.HasSuffix(r.url, "/favicon.ico") && r.kind != "XHR" && r.kind != "Fetch" {
		n.failed = append(n.failed, r)
	}
}

func (n *deckNet) reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.open, n.failed = map[string]deckRequest{}, nil
}

func (n *deckNet) pending() []deckRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]deckRequest, 0, len(n.open))
	for _, r := range n.open {
		out = append(out, r)
	}
	return out
}

func (n *deckNet) missing() []deckRequest {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.failed)
}

// watch starts following what the tab loads.
func (t *deckTab) watch() error {
	if t.net != nil {
		return nil
	}
	n := &deckNet{open: map[string]deckRequest{}}
	t.s.br.cdp.on(func(ev cdpEvent) {
		if ev.SessionID == t.session && strings.HasPrefix(ev.Method, "Network.") {
			n.event(ev)
		}
	})
	if _, err := t.call("Network.enable", nil); err != nil {
		return err
	}
	// Every board listens for changes to itself, and each keeps a connection for that. A browser opens six to a server:
	// in a deck of seven boards the last ones would have none left to load by. An export needs no news.
	if _, err := t.call("Network.setBlockedURLs", map[string]any{"urls": []string{t.s.base + "/__lib/events*"}}); err != nil {
		return err
	}
	t.net = n
	return nil
}

// visit opens an address without waiting for its files: settle does that, and it hears when the job is stopped.
func (t *deckTab) visit(url string) error {
	r, err := t.callLong("Page.navigate", map[string]any{"url": url})
	if err != nil {
		return err
	}
	if msg, _ := r["errorText"].(string); msg != "" {
		return errors.New(locale.Pick("the board did not open: ", "доска не открылась: ") + msg)
	}
	return nil
}

// parsed waits until the page in the tab has been read; its files may still be on their way.
func (t *deckTab) parsed(ctx context.Context) error {
	for began := time.Now(); ; {
		v, err := t.eval("document.readyState !== 'loading'")
		if err != nil {
			return err
		}
		if v == true {
			return nil
		}
		if time.Since(began) >= deckLoadMax {
			return errors.New(locale.Pick("the board did not load in time", "доска не успела загрузиться"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(deckSettleEvery):
		}
	}
}

// deckLook says what the documents of WINDOWS still wait for and how they look now. A picture marked lazy is asked
// for at once: nobody scrolls an export.
const deckLook = `(() => {
  const waits = new Set();
  let mark = '';
  const look = (w, nested) => {
    let d;
    try { d = w && w.document; } catch (e) { return; }
    if (!d) return;
    if (d.readyState !== 'complete' || (!nested && w !== window && w.location.href === 'about:blank')) { waits.add('page'); return; }
    if (d.fonts && d.fonts.status !== 'loaded') waits.add('fonts');
    for (const i of d.images) {
      if (i.loading === 'lazy') i.loading = 'eager';
      if (!i.complete && (i.currentSrc || i.getAttribute('src'))) waits.add('images');
    }
    for (const p of d.querySelectorAll('.sc-placeholder')) if (!p.querySelector('.sc-placeholder-error')) waits.add('components');
    for (const v of d.querySelectorAll('video')) {
      if (v.hasAttribute('data-tk-still')) { mark += 's'; continue; }
      const src = v.currentSrc || v.getAttribute('src') || v.querySelector('source');
      if (src && !v.error && v.readyState < 2 && !(v.poster && v.preload === 'none')) {
        if (v.preload === 'none' || v.preload === 'metadata') v.preload = 'auto';
        waits.add('video');
      }
    }
    const root = d.documentElement;
    mark += d.getElementsByTagName('*').length + ':' + (root ? root.scrollHeight : 0) + ' ';
    for (const f of d.querySelectorAll('iframe')) look(f.contentWindow, true);
  };
  for (const w of WINDOWS) look(w, false);
  return JSON.stringify({ waits: [...waits], mark });
})()`

// deckFinish leaves the documents of WINDOWS as they stand at rest: what fades in has faded in, the library's own bar
// is gone. An endless animation goes on.
const deckFinish = `(() => {
  const finish = (d) => {
    if (!d) return;
    d.querySelectorAll('[data-tk-library-bar],[data-tk-library-mark]').forEach((n) => n.remove());
    for (const a of d.getAnimations ? d.getAnimations() : []) {
      try { if (a.effect && Number.isFinite(a.effect.getComputedTiming().endTime)) a.finish(); } catch (e) {}
    }
  };
  for (const w of WINDOWS) { try { finish(w.document); } catch (e) {} }
  return true;
})()`

// deckStills lets go of the videos of WINDOWS whose picture is there: it stays as the poster, in the same place. A
// browser opens six connections to a server and a playing video keeps one, so the videos of the first boards of a print
// page would leave the next boards none to load by.
const deckStills = `(() => {
  const still = (d) => {
    if (!d) return;
    for (const v of d.querySelectorAll('video:not([data-tk-still])')) {
      if (v.readyState < 2 || !v.videoWidth || !(v.paused || v.ended || v.currentTime > 0.4)) continue;
      try {
        if (!v.getAttribute('poster')) {
          const c = d.createElement('canvas');
          c.width = v.videoWidth; c.height = v.videoHeight;
          c.getContext('2d').drawImage(v, 0, 0);
          v.poster = c.toDataURL('image/jpeg', 0.92);
        }
      } catch (e) { continue; }
      v.setAttribute('data-tk-still', '');
      v.removeAttribute('src');
      v.querySelectorAll('source').forEach((s) => s.removeAttribute('src'));
      v.load();
    }
    for (const f of d.querySelectorAll('iframe')) { try { still(f.contentDocument); } catch (e) {} }
  };
  for (const w of WINDOWS) { try { still(w.document); } catch (e) {} }
  return true;
})()`

func deckIn(script, windows string) string { return strings.Replace(script, "WINDOWS", windows, 1) }

// settle waits until the documents of windows (a script's list of them) are ready to be shown. It gives back what they
// lack for good.
func (t *deckTab) settle(ctx context.Context, windows string) ([]string, error) {
	began := time.Now()
	look := deckIn(deckLook, windows)
	mark, same, ready := "", began, time.Time{}
	var lacks []string
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		v, err := t.evalPage(look)
		if err != nil {
			return nil, err
		}
		var now struct {
			Waits []string `json:"waits"`
			Mark  string   `json:"mark"`
		}
		raw, _ := v.(string)
		if err := json.Unmarshal([]byte(raw), &now); err != nil {
			return nil, err
		}
		if windows != "[window]" && windows != deckPlayerWindow {
			if _, err := t.evalPage(deckIn(deckStills, windows)); err != nil {
				return nil, err
			}
		}
		pending := t.net.pending()
		at := time.Now()
		if state := fmt.Sprint(now.Mark, now.Waits, len(pending)); state != mark {
			mark, same = state, at
		}
		calm := at.Sub(same)
		if len(now.Waits) == 0 && len(pending) == 0 {
			if ready.IsZero() {
				ready = at
			}
			if at.Sub(began) >= deckSettle && (calm >= deckSettleQuiet || at.Sub(ready) >= deckSettleGrow) {
				break
			}
		} else {
			ready = time.Time{}
			if len(pending) == 0 && calm >= deckSettleStuck {
				lacks = now.Waits
				break
			}
		}
		if at.Sub(began) >= deckLoadMax {
			// The board's own files are slow: what is in the tab is not the board. A foreign host that keeps silent is
			// not waited for by the board either.
			for _, r := range pending {
				if strings.HasPrefix(r.url, t.s.base+"/") {
					return nil, errors.New(locale.Pick("did not load in time: ", "не успело загрузиться: ") + deckFileOf(r.url))
				}
			}
			if slices.Contains(now.Waits, "page") {
				return nil, errors.New(locale.Pick("the board did not load in time", "доска не успела загрузиться"))
			}
			for _, r := range pending {
				lacks = append(lacks, deckFileOf(r.url))
			}
			break
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(deckSettleEvery):
		}
	}
	if _, err := t.evalPage(deckIn(deckFinish, windows)); err != nil {
		return nil, err
	}
	return lacks, nil
}

// deckFileOf is a file's name as a person knows it.
func deckFileOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	name := path.Base(u.Path)
	if name == "." || name == "/" {
		return u.Host
	}
	return name
}

var deckLackWords = map[string][2]string{
	"fonts":      {"a font", "шрифт"},
	"images":     {"a picture", "картинка"},
	"components": {"a component", "компонент"},
	"video":      {"a video", "видео"},
	"page":       {"a part of the page", "часть страницы"},
}

// lacking tells the job what a slide went without: the files that did not come and what never showed.
func (r DeckExportRun) lacking(title string, missing []deckRequest, lacks []string) {
	if r.Lacks == nil {
		return
	}
	var names []string
	add := func(v string) {
		if v != "" && !slices.Contains(names, v) {
			names = append(names, v)
		}
	}
	for _, m := range missing {
		add(deckFileOf(m.url))
	}
	if len(names) == 0 {
		for _, v := range lacks {
			if w, ok := deckLackWords[v]; ok {
				v = locale.Pick(w[0], w[1])
			}
			add(v)
		}
	}
	if len(names) > deckNotesMax {
		names = append(names[:deckNotesMax], "…")
	}
	if len(names) > 0 {
		r.Lacks(title, strings.Join(names, ", "))
	}
}

// deckLacks are the slides that went without the same thing: a logo that did not come is said once for a whole deck.
type deckLacks struct {
	what   string
	titles []string
}

func addLack(all []deckLacks, title, what string) []deckLacks {
	for i := range all {
		if all[i].what == what {
			if !slices.Contains(all[i].titles, title) {
				all[i].titles = append(all[i].titles, title)
			}
			return all
		}
	}
	return append(all, deckLacks{what, []string{title}})
}

// deckNote is what a job says about its file: first what did not load, then the rest.
func deckNote(lacks []deckLacks, notes []string) string {
	var out []string
	for _, l := range lacks {
		titles := l.titles
		if len(titles) > deckNotesMax {
			titles = append(slices.Clone(titles[:deckNotesMax]), "…")
		}
		out = append(out, locale.Pick("did not load: ", "не загрузилось: ")+l.what+" («"+strings.Join(titles, "», «")+"»)")
	}
	return strings.ReplaceAll(strings.Join(append(out, notes...), "; "), "«…»", "…")
}

// deckFailure is an export's error in words for a person: a browser that died says only that its pipe is closed.
func deckFailure(err error) string {
	if strings.Contains(err.Error(), "CDP closed") {
		return locale.Pick("The browser that draws the export closed before the file was ready. Try again",
			"Браузер, который рисует экспорт, закрылся раньше времени. Попробуйте ещё раз")
	}
	return err.Error()
}
