package design

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
)

// How a board moves, read from the board itself. It is shown in a frame the way the deck's player shows it (the player's
// messages, its steps), and everything that moves is caught and held still by the browser's own clock of animations:
// what comes in, when, for how long and along what way is measured, whatever style or script asked for it.

// deckPlayerWindow is the board in the tab of a player.
const deckPlayerWindow = "[document.querySelector('iframe').contentWindow]"

// player makes the tab show boards as the deck's player does: in a frame, told of the show.
func (t *deckTab) player(ctx context.Context, first deckSlideSrc) error {
	// Any page of the library's server is of its origin, which lets the scripts reach into the frame.
	if err := t.watch(); err != nil {
		return err
	}
	if err := t.visit(t.s.url(first)); err != nil {
		return err
	}
	if err := t.parsed(ctx); err != nil {
		return err
	}
	if _, err := t.evalPage(`document.open();document.write('<!doctype html><meta charset=utf-8><title>deck</title><body>');document.close();true`); err != nil {
		return err
	}
	t.framed = true
	return nil
}

// place puts a board in the player's frame. The frame is a new one each time: until its board comes it is seen to be
// empty.
func (t *deckTab) place(url string) error {
	_, err := t.evalPage(`(() => {
  document.querySelectorAll('iframe').forEach((f) => f.remove());
  const f = document.createElement('iframe');
  f.style.cssText = 'position:fixed;left:0;top:0;width:100vw;height:100vh;border:0;background:transparent';
  f.src = ` + jsString(url) + `;
  document.body.append(f);
  return true;
})()`)
	return err
}

// tell sends the board a message of the player.
func (t *deckTab) tell(message string) error {
	_, err := t.evalPage(`(() => {
  const w = document.querySelector('iframe').contentWindow;
  document.documentElement.style.colorScheme = w.getComputedStyle(w.document.documentElement).colorScheme;
  w.postMessage(` + message + `, '*');
  return true;
})()`)
	return err
}

// Keep the same numbering as deckStepOf in the player. A nested picture cannot appear before
// both its own step and its containing card, even when the card's number is larger.
const deckStepValue = `((el) => {
  const v = Math.floor(Number(el.getAttribute('data-step')));
  return v > 0 && Number.isFinite(v) ? Math.min(v, 200) : 0;
})`

const deckMediaStep = `((el) => {
  let step = 0;
  for (let n = el; n; n = n.parentElement) step = Math.max(step, ` + deckStepValue + `(n));
  return step;
})`

// deckStep brings the board to its n-th click as the player does (past the last one it stays at the last) and says what
// steps it has. With rest, everything a step sets in motion is at its end at once.
const deckStep = `(async (n, rest) => {
  await new Promise((ok) => setTimeout(ok, 0));
  const all = [...document.querySelectorAll('[data-step]')];
  const of = ` + deckStepValue + `;
  const steps = [...new Set(all.map(of).filter((v) => v))].sort((a, b) => a - b);
  // A plain page has no player's script in it to hide what has not come yet.
  if (steps.length && !document.documentElement.hasAttribute('data-tk-deck') && !document.getElementById('tk-steps')) {
    const css = document.createElement('style');
    css.id = 'tk-steps';
    css.textContent = '[data-step]:not([data-step-on]){opacity:0 !important;visibility:hidden !important}[data-step][data-step-on]{transition:opacity 360ms ease}';
    document.head.append(css);
  }
  const upTo = n > 0 ? steps[Math.min(n, steps.length) - 1] || 0 : 0;
  for (const el of all) {
    const behind = el.parentElement?.closest('[data-step]:not([data-step-on])');
    el.toggleAttribute('data-step-on', !behind && of(el) <= upTo);
  }
  if (rest) {
    const still = () => document.getAnimations().forEach((a) => {
      try { if (Number.isFinite(a.effect.getComputedTiming().endTime)) a.finish(); else a.pause(); } catch (e) {}
    });
    for (let i = 0; i < 3; i++) { still(); await new Promise((ok) => requestAnimationFrame(ok)); }
    still();
  }
  return JSON.stringify(steps);
})(%d, %t)`

func (t *deckTab) step(n int, rest bool) (steps []int, err error) {
	if err := t.tell(fmt.Sprintf("{type:'tk:deck-step',n:%d}", n)); err != nil {
		return nil, err
	}
	v, err := t.eval(fmt.Sprintf(deckStep, n, rest))
	if err != nil {
		return nil, err
	}
	raw, _ := v.(string)
	err = json.Unmarshal([]byte(raw), &steps)
	return steps, err
}

// deckHold catches every animation of the board from now on as it begins, and stops it there.
const deckHold = `(() => {
  const held = (window.__tkHeld = { seen: new Map(), moment: 0 });
  const look = () => {
    for (const a of document.getAnimations()) if (!held.seen.has(a)) { a.pause(); held.seen.set(a, held.moment); }
    requestAnimationFrame(look);
  };
  look();
  return true;
})()`

// deckPathOf is a function: where an element is in the page, for finding it again when the page is opened anew.
const deckPathOf = `((el) => { const at = []; for (let n = el; n && n !== document.body; n = n.parentElement) { if (!n.parentElement) return null; at.unshift([...n.parentElement.children].indexOf(n)); } return at; })`

// deckTracks measures what a moment of the board set in motion, by turning the held animations through their time,
// and leaves them at their end.
const deckTracks = `(async (moment) => {
  await new Promise((ok) => setTimeout(ok, 120));
  const held = window.__tkHeld, pathOf = ` + deckPathOf + `;
  held.moment = moment + 1;
  // Read timing before seeking. Reading it between writes to currentTime can flush the page for
  // every animation on every sample, and looking up the parent tracks by pairs is quadratic.
  const timings = new Map(), targets = new Map();
  for (const [a, m] of held.seen) {
    if (m !== moment || !a.effect?.target?.isConnected) continue;
    const c = a.effect.getComputedTiming();
    if (!Number.isFinite(c.endTime) || c.endTime <= 0 || c.endTime > 20000) continue;
    timings.set(a, c);
    if (a.effect.pseudoElement) continue;
    const el = a.effect.target;
    if (!targets.has(el)) targets.set(el, []);
    targets.get(el).push(c);
  }
  const once = [...timings.keys()], end = (a) => timings.get(a).endTime;
  const own = once.filter((a) => !a.effect.pseudoElement);
  const seek = (t) => once.forEach((a) => { try { a.currentTime = Math.min(t, end(a) + 1); } catch (e) {} });
  const angle = (cs) => {
    let r = parseFloat(cs.rotate) || 0;
    if (cs.transform !== 'none') { const m = new DOMMatrix(cs.transform); r += (Math.atan2(m.b, m.a) * 180) / Math.PI; }
    return r;
  };
  const inset = (v) => {
    const m = /^inset\(([^)]*?)(?:\s+round.*)?\)$/.exec(v);
    if (!m) return null;
    const s = m[1].trim().split(/\s+/);
    return [s[0], s[1] ?? s[0], s[2] ?? s[0], s[3] ?? s[1] ?? s[0]].map((x) => (x.endsWith('%%') ? parseFloat(x) : parseFloat(x) === 0 ? 0 : NaN));
  };
  const measure = (el, t) => {
    const r = el.getBoundingClientRect(), cs = getComputedStyle(el);
    let o = cs.visibility === 'hidden' ? 0 : 1;
    for (let n = el; n && n.nodeType === 1; n = n.parentElement) o *= Number(getComputedStyle(n).opacity);
    return { t, x: r.left + r.width / 2, y: r.top + r.height / 2, w: r.width, h: r.height, o, r: angle(cs),
      clip: cs.clipPath, dash: cs.strokeDasharray + '|' + cs.strokeDashoffset };
  };
  const tracks = new Map(), when = new Map();
  for (const el of targets.keys()) {
    tracks.set(el, []);
    const at = new Set([0]);
    for (let n = el; n; n = n.parentElement) {
      for (const c of targets.get(n) || []) {
        const from = c.delay, long = c.endTime - c.delay - c.endDelay;
        for (let k = 0; k <= 12; k++) at.add(Math.min(c.endTime, Math.max(0, Math.round((from + (long * k) / 12) * 10) / 10)));
      }
    }
    at.forEach((t) => { if (!when.has(t)) when.set(t, []); when.get(t).push(el); });
  }
  const last = Math.max(0, ...once.map(end)) + 1;
  for (const t of [...when.keys(), last].sort((a, b) => a - b)) {
    seek(t);
    for (const el of t === last ? tracks.keys() : when.get(t)) tracks.get(el).push(measure(el, t));
  }
  const out = [];
  const moved = new Set();
  for (const [el, points] of tracks) {
    const z = points[points.length - 1];
    if (z.o < 0.02 || z.w + z.h < 1) continue;
    const near = (a, b, by) => Math.abs(a - b) <= by;
    const still = (p) => near(p.x, z.x, 0.4) && near(p.y, z.y, 0.4) && near(p.w, z.w, 0.6) && near(p.h, z.h, 0.6) && near(p.o, z.o, 0.01) &&
      near(p.r, z.r, 0.1) && p.clip === z.clip && p.dash === z.dash;
    if (points.every(still)) continue;
    moved.add(el);
    const track = { path: pathOf(el), points: points.map(({ clip, dash, ...p }) => p), last: points.filter((p) => !still(p)).pop().t, wipe: '', flips: [] };
    // What is drawn along a line, or uncovered by a shape that is no straight edge, is kept as pictures of it one by one.
    const clipped = points.filter((p) => p.clip !== z.clip), drawn = points.filter((p) => p.dash !== z.dash);
    if (clipped.length || drawn.length) {
      const from = inset((clipped[0] || z).clip), to = z.clip === 'none' ? [0, 0, 0, 0] : inset(z.clip);
      const sides = from && to && from.every(Number.isFinite) ? from.map((v, i) => (v - to[i] > 50 ? i : -1)).filter((i) => i >= 0) : [];
      if (!drawn.length && sides.length === 1) {
        track.wipe = ['down', 'left', 'up', 'right'][sides[0]];
        const begins = clipped.filter((p) => p.clip === clipped[0].clip).pop();
        track.from = begins.t;
      } else {
        const moving = clipped.concat(drawn).sort((a, b) => a.t - b.t);
        const begins = (track.from = moving.filter((p) => p.clip === moving[0].clip && p.dash === moving[0].dash).pop().t), ends = track.last;
        const many = Math.max(6, Math.min(16, Math.round((ends - begins) / 55)));
        for (let k = 1; k <= many; k++) {
          const t = begins + ((ends - begins) * k) / many;
          track.flips.push({ t: begins + ((ends - begins) * (k - 1)) / many, at: k === many ? last : t });
        }
      }
    }
    out.push([el, track]);
  }
  // The looks of those pictures are read at their own times.
  for (const [el, track] of out) for (const f of track.flips) {
    seek(f.at);
    const cs = getComputedStyle(el);
    f.style = { 'stroke-dasharray': cs.strokeDasharray, 'stroke-dashoffset': cs.strokeDashoffset, 'clip-path': cs.clipPath };
  }
  // Colours turn too, without anything moving: how long is what a click's other changes take.
  const turns = own.filter((a) => !moved.has(a.effect.target)).map(end).filter((v) => v >= 100 && v < 3000);
  once.forEach((a) => { try { a.finish(); } catch (e) {} });
  return JSON.stringify({ tracks: out.map((e) => e[1]).filter((t) => t.path), turnMs: turns.length ? Math.round(Math.min(...turns)) : 0 });
})(%d)`

type deckPose struct {
	T float64 `json:"t"`
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
	O float64 `json:"o"`
	R float64 `json:"r"`
}

// deckTrack is the way of one element of a board at one moment: 0 is the slide's opening, n its n-th click.
type deckTrack struct {
	Moment int        `json:"moment"`
	Path   []int      `json:"path"`
	Points []deckPose `json:"points"`
	Last   float64    `json:"last"`
	From   float64    `json:"from"`
	Wipe   string     `json:"wipe"`
	Flips  []deckFlip `json:"flips"`
}

// deckFlip is a look of an element that is shown as pictures one after another, from the time T on.
type deckFlip struct {
	T     float64           `json:"t"`
	Style map[string]string `json:"style"`
}

// deckMotion is everything a board does by itself: its tracks, and how long the changes of each click take.
type deckMotion struct {
	tracks []deckTrack
	turnMs []int
	clips  []pptxVideo
	paths  [][]int // where the boxes of the clips are
	left   bool    // an animation stayed a picture
}

// deckTracksMax is how many things of a slide may move, each a picture of its own.
const deckTracksMax = 60

// readMotion plays the board that is in the tab and writes down what it does. The board must be opened again after it.
func (t *deckTab) readMotion(ctx context.Context, sl deckSlideSrc, k float64) (deckMotion, error) {
	var m deckMotion
	steps, err := t.step(0, true)
	if err != nil {
		return m, err
	}
	if _, err := t.eval(deckHold); err != nil {
		return m, err
	}
	if _, err := t.call("Emulation.setEmulatedMedia", map[string]any{"media": "screen", "features": []map[string]any{{"name": "prefers-reduced-motion", "value": "no-preference"}}}); err != nil {
		return m, err
	}
	if err := t.tell("{type:'tk:deck-live',on:true}"); err != nil {
		return m, err
	}
	for n := range len(steps) + 1 {
		if err := ctx.Err(); err != nil {
			return m, err
		}
		if n > pptxStagesMax {
			break
		}
		if n > 0 {
			if _, err := t.step(n, false); err != nil {
				return m, err
			}
		}
		v, err := t.eval(fmt.Sprintf(deckTracks, n))
		if err != nil {
			return m, err
		}
		var got struct {
			Tracks []deckTrack `json:"tracks"`
			TurnMs int         `json:"turnMs"`
		}
		raw, _ := v.(string)
		if err := json.Unmarshal([]byte(raw), &got); err != nil {
			return m, err
		}
		for _, tr := range got.Tracks {
			tr.Moment = n
			m.tracks = append(m.tracks, tr)
		}
		m.turnMs = append(m.turnMs, got.TurnMs)
		// A loop hidden inside a later step isn't visible on entry. Only record a region once,
		// at the step that reveals it, within the same budget for the entire slide.
		value := 0
		if n > 0 {
			value = steps[n-1]
		}
		clips, paths, left := captureDeckAnimClips(ctx, t, k, value, pptxAnimClipMaxPerSld-len(m.clips))
		for i := range clips {
			clips[i].Step = n
		}
		m.clips = append(m.clips, clips...)
		m.paths = append(m.paths, paths...)
		m.left = m.left || left
	}
	// What moves inside a recorded clip is in the clip. What a later click moves again keeps its first way. What moves by
	// less than anyone sees does not move.
	var kept []deckTrack
	for _, tr := range m.tracks {
		inClip := slices.ContainsFunc(m.paths, func(p []int) bool { return len(tr.Path) > len(p) && slices.Equal(tr.Path[:len(p)], p) })
		z := tr.Points[len(tr.Points)-1]
		e := tr.effect([4]float64{z.X - z.W/2, z.Y - z.H/2, z.W, z.H}, float64(sl.W), float64(sl.H))
		if still := e.Shown && e.Moves == nil; !still && !inClip && !slices.ContainsFunc(kept, func(o deckTrack) bool { return slices.Equal(o.Path, tr.Path) }) {
			kept = append(kept, tr)
		}
	}
	m.tracks = kept
	return m, nil
}

// effect is the track as an effect of a shape whose box on the board is box (x, y, w, h); w and h are the board's size.
// A shape inside what moves goes the way of the whole: a word of a card that grows moves away from its middle.
func (tr deckTrack) effect(box [4]float64, w, h float64) *pptxEffect {
	z := tr.Points[len(tr.Points)-1]
	seen := func(p deckPose) bool { return p.O > 0.02*z.O && p.W*p.H >= 0.25 || z.W*z.H < 1 && p.O > 0.02*z.O }
	hidden := -1
	for i, p := range tr.Points {
		if seen(p) {
			break
		}
		hidden = i
	}
	e := &pptxEffect{Shown: hidden < 0 && len(tr.Flips) == 0 && tr.Wipe == "", Wipe: tr.Wipe}
	from := 0
	switch {
	case hidden >= 0:
		from = hidden
	case tr.Wipe == "" && len(tr.Flips) == 0:
		same := func(a, b deckPose) bool { a.T = b.T; return a == b }
		for from+1 < len(tr.Points) && same(tr.Points[from+1], tr.Points[0]) {
			from++
		}
	}
	start, end := tr.Points[from].T, tr.Last
	if tr.Wipe != "" || len(tr.Flips) > 0 {
		start = max(start, tr.From)
	}
	for _, p := range tr.Points {
		if p.T > tr.Last {
			end = p.T
			break
		}
	}
	end = min(end, z.T-1)
	e.DelayMs, e.DurMs = int(math.Round(start)), max(1, int(math.Round(end-start)))
	if hidden >= 0 {
		// PowerPoint fades evenly, a board quickly first and slowly then: the even fade is as long as makes as much of the
		// shape seen over the time.
		unseen := 0.0
		for i := from; i+1 < len(tr.Points); i++ {
			p, q := tr.Points[i], tr.Points[i+1]
			if q.T <= start {
				continue
			}
			t0 := max(p.T, start)
			unseen += (q.T - t0) * (2 - min(1, p.O/z.O) - min(1, q.O/z.O)) / 2
		}
		if ms := int(math.Round(2 * unseen)); ms >= 20 {
			e.FadeMs = ms
		}
	}
	cx, cy := box[0]+box[2]/2, box[1]+box[3]/2
	moves := false
	for _, p := range tr.Points[from:] {
		if p.T < start || p.T > end && len(e.Moves) > 0 && e.Moves[len(e.Moves)-1].At >= 1 {
			continue
		}
		mv := pptxMove{At: min(1, (p.T-start)/max(1, end-start)), SX: 1, SY: 1, Turn: p.R - z.R}
		if math.Abs(p.R) < 0.1 && math.Abs(z.R) < 0.1 {
			mv.Turn = 0
			if z.W > 0.5 {
				mv.SX = p.W / z.W
			}
			if z.H > 0.5 {
				mv.SY = p.H / z.H
			}
		}
		mv.DX, mv.DY = (p.X-z.X+(cx-z.X)*(mv.SX-1))/w, (p.Y-z.Y+(cy-z.Y)*(mv.SY-1))/h
		moves = moves || math.Abs(mv.DX) > 3e-4 || math.Abs(mv.DY) > 3e-4 || math.Abs(mv.SX-1) > 2e-3 || math.Abs(mv.SY-1) > 2e-3 || math.Abs(mv.Turn) > 0.1
		e.Moves = append(e.Moves, mv)
	}
	if len(tr.Flips) > 0 {
		// The words of something drawn piece by piece come with it.
		e.Moves, e.FadeMs = nil, e.DurMs
	}
	if n := len(e.Moves); !moves || n < 2 {
		e.Moves = nil
	} else {
		e.Moves[n-1] = pptxMove{At: 1, SX: 1, SY: 1}
	}
	if e.Moves == nil && e.Wipe == "" {
		e.DurMs = max(e.FadeMs, 1)
	}
	return e
}
