package design

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// A PNG or a PDF of a page as the person has it open: at the width and the height of the device on their
// screen, with the settings and the state of that moment. The state comes as the page's markup (snapshotOf in
// texts/client.js), put in the place of the board's file; without it the board is opened afresh at the same size.

// BoardView is the page on the person's screen.
type BoardView struct {
	W, H int
	// Y is where the page was scrolled to.
	Y int
	// HTML is the page's markup as it stands; "" opens the board's own file.
	HTML string
}

const (
	boardViewBodyMax = 16 << 20
	pageViewMinSide  = 100
	pageViewMaxSide  = 4096
	// pageViewMaxPx is the longest side of a picture Chrome takes.
	pageViewMaxPx = 16000
)

// readBoardView is the view of a request; nil when it names none. The markup is read only when trusted.
func readBoardView(v any, trusted bool) *BoardView {
	o, ok := v.(*jsvalue.Object)
	if !ok || o == nil {
		return nil
	}
	side := func(k string) int {
		n, _ := Field(o, k).(float64)
		return int(n)
	}
	view := &BoardView{W: side("w"), H: side("h")}
	if view.W < pageViewMinSide || view.H < pageViewMinSide || view.W > pageViewMaxSide || view.H > pageViewMaxSide {
		return nil
	}
	if y := side("y"); y > 0 && y <= siteShotMaxScroll {
		view.Y = y
	}
	if trusted {
		view.HTML, _ = Field(o, "html").(string)
	}
	return view
}

// pageViewScrolls puts the lists inside the page where the person left them.
const pageViewScrolls = `(() => {
  document.querySelectorAll('[data-tk-scroll]').forEach((el) => {
    const [x, y] = el.getAttribute('data-tk-scroll').split(',').map(Number);
    el.scrollTo({ left: x, top: y, behavior: 'instant' });
  });
  return true;
})()`

// boardViewWhole is the height of the whole page, or 0 when a window lies over all of it (an open menu, a sheet) or the
// page does not scroll: the screen alone is then what the person sees. A bar held at the foot of the screen goes to the
// foot of the page, where it covers nothing.
const boardViewWhole = `(() => {
  const w = innerWidth, h = innerHeight;
  const fixedOf = (el) => { for (; el; el = el.parentElement) if (getComputedStyle(el).position === 'fixed') return el; return null; };
  const over = new Set();
  for (const x of [0.1, 0.5, 0.9]) for (const y of [0.1, 0.3, 0.5, 0.7, 0.9]) over.add(fixedOf(document.elementFromPoint(w * x, h * y)));
  if (!over.has(null)) return 0;
  const tall = ` + deckPageHeight + `;
  if (tall <= h) return 0;
  for (const el of document.querySelectorAll('body *')) {
    const look = getComputedStyle(el);
    if (look.position === 'sticky' && look.bottom !== 'auto' && look.top === 'auto') {
      el.style.setProperty('position', 'relative', 'important');
      el.style.setProperty('bottom', 'auto', 'important');
      continue;
    }
    if (look.position !== 'fixed' || fixedOf(el.parentElement)) continue;
    const box = el.getBoundingClientRect();
    if (box.height === 0 || box.top < h / 2 || box.top > h || box.bottom < h * 0.7) continue;
    el.style.setProperty('transition', 'none', 'important');
    el.style.setProperty('translate', '0 ' + (tall - h) + 'px', 'important');
  }
  return tall;
})()`

// answerDocument gives html in the place of the next document the tab asks for; the rest go their way.
func (t *deckTab) answerDocument(html string) (stop func(), err error) {
	given := false
	off := t.s.br.cdp.on(func(ev cdpEvent) {
		if ev.SessionID != t.session || ev.Method != "Fetch.requestPaused" {
			return
		}
		id, _ := ev.Params["requestId"].(string)
		first := !given
		given = true
		// The listener runs where the replies are read: a call from it would wait for itself.
		go func() {
			if !first {
				_, _ = t.call("Fetch.continueRequest", map[string]any{"requestId": id})
				return
			}
			_, _ = t.callLong("Fetch.fulfillRequest", map[string]any{
				"requestId": id, "responseCode": 200,
				"responseHeaders": []map[string]any{{"name": "Content-Type", "value": "text/html; charset=utf-8"}},
				"body":            base64.StdEncoding.EncodeToString([]byte(html)),
			})
		}()
	})
	if _, err := t.call("Fetch.enable", map[string]any{"patterns": []map[string]any{{"urlPattern": "*", "resourceType": "Document"}}}); err != nil {
		off()
		return nil, err
	}
	return func() {
		off()
		_, _ = t.call("Fetch.disable", nil)
	}, nil
}

// viewPNG is a picture of the whole page as the view shows it, and the page's height in CSS px. The window stays the
// device's, so what is measured by its height (100vh) is what the person sees.
func (t *deckTab) viewPNG(ctx context.Context, sl deckSlideSrc, v BoardView) ([]byte, int, error) {
	if err := t.view(v.W, v.H, 1); err != nil {
		return nil, 0, err
	}
	if v.HTML != "" {
		stop, err := t.answerDocument(v.HTML)
		if err != nil {
			return nil, 0, err
		}
		defer stop()
	}
	if err := t.watch(); err != nil {
		return nil, 0, err
	}
	t.net.reset()
	if err := t.visit(t.s.url(sl)); err != nil {
		return nil, 0, err
	}
	if _, err := t.settle(ctx, "[window]"); err != nil {
		return nil, 0, err
	}
	if v.HTML != "" {
		if _, err := t.eval(pageViewScrolls); err != nil {
			return nil, 0, err
		}
	}
	h, y := v.H, 0
	if n, err := t.eval(boardViewWhole); err == nil {
		if f, ok := n.(float64); ok && int(f) > h {
			h = min(int(f), pageViewMaxPx)
		} else if v.Y > 0 {
			if _, err := t.eval(fmt.Sprintf("window.scrollTo({top:%d,behavior:'instant'});true", v.Y)); err != nil {
				return nil, 0, err
			}
			if n, err := t.eval("Math.round(scrollY)"); err == nil {
				f, _ := n.(float64)
				y = int(f)
			}
			sleepSettle()
		}
	}
	scale := min(deckScale(v.W), float64(pageViewMaxPx)/float64(h))
	if err := t.view(v.W, v.H, scale); err != nil {
		return nil, 0, err
	}
	r, err := t.callLong("Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": true,
		"clip": map[string]any{"x": 0, "y": y, "width": v.W, "height": h, "scale": 1}})
	if err != nil {
		return nil, 0, err
	}
	data, _ := r["data"].(string)
	if data == "" {
		return nil, 0, errors.New("the browser gave no picture")
	}
	pic, err := base64.StdEncoding.DecodeString(data)
	return pic, h, err
}

// viewPDF is the same picture as a PDF of one page of its size.
func viewPDF(ctx context.Context, tab *deckTab, sl deckSlideSrc, run DeckExportRun) ([]byte, error) {
	pic, h, err := tab.viewPNG(ctx, sl, *run.View)
	if err != nil {
		return nil, err
	}
	run.Progress(0.6)
	w := run.View.W
	if err := tab.view(w, run.View.H, 1); err != nil {
		return nil, err
	}
	if err := tab.navigate("about:blank"); err != nil {
		return nil, err
	}
	doc := fmt.Sprintf(`<!doctype html><meta charset=utf-8><style>@page{size:%dpx %dpx;margin:0}html,body{margin:0;padding:0}img{display:block;width:%dpx;height:%dpx}</style><img src="data:image/png;base64,%s">`,
		w, h, w, h, base64.StdEncoding.EncodeToString(pic))
	if _, err := tab.eval("document.open();document.write(" + jsString(doc) + ");document.close();document.images[0].decode().then(() => true)"); err != nil {
		return nil, err
	}
	return printToPDF(tab, w, h)
}
