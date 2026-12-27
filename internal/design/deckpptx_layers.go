package design

import (
	"bytes"
	"encoding/json"
	"fmt"
	img "image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// What a slide shows step by step, and what lies over its videos. The picture under a slide is flat, so whatever comes
// in or changes by itself is cut out of it: a picture of the thing alone, see-through around it, that PowerPoint moves
// as the board did, with the words of the thing over it.

// pptxStagesMax is how many steps of a slide are taken apart; each costs pictures of the slide.
const pptxStagesMax = 24

// deckMark finds the elements of paths (a list) in the page opened anew and numbers them. It says which are there.
const deckMark = `((paths) => JSON.stringify(paths.map((path, i) => {
  let n = document.body;
  for (const at of path) n = n && n.children[at];
  if (!n) return false;
  n.setAttribute('data-tk-actor', String(i));
  return true;
})))(%s)`

// deckActorAt says for each of paths which numbered element it is in, -1 for none.
const deckActorAt = `((paths) => JSON.stringify(paths.map((path) => {
  let n = document.body;
  for (const at of path) n = n && n.children[at];
  const by = n && n.closest('[data-tk-actor]');
  return by ? Number(by.getAttribute('data-tk-actor')) : -1;
})))(%s)`

// deckHide hides the numbered elements of a list and shows the others, at once: a transition of the board would show
// them half way, and an animation taken off and put back would begin again.
const deckHide = `((hidden) => new Promise((ok) => {
  if (!document.getElementById('tk-hide')) {
    const css = document.createElement('style');
    css.id = 'tk-hide';
    css.textContent = '*,*::before,*::after{transition:none !important}';
    document.head.append(css);
  }
  document.querySelectorAll('[data-tk-actor]').forEach((el) => {
    if (el.hasAttribute('data-tk-style')) { el.setAttribute('style', el.getAttribute('data-tk-style')); el.removeAttribute('data-tk-style'); }
    if (!hidden.includes(Number(el.getAttribute('data-tk-actor')))) return;
    el.setAttribute('data-tk-style', el.getAttribute('style') || '');
    el.style.setProperty('opacity', '0', 'important');
  });
  requestAnimationFrame(() => requestAnimationFrame(() => ok(true)));
}))(%s)`

// deckAlone leaves on the page the i-th numbered element alone, dressed in style, without the numbered ones inside it,
// and gives the box it is in with room for its shadow; null when there is nothing to see.
const deckAlone = `((i, style) => new Promise((ok) => {
  const el = document.querySelector('[data-tk-actor="' + i + '"]');
  const seen = [el, ...el.querySelectorAll('*')].filter((n) => n.closest('[data-tk-actor]') === el && n.tagName !== 'VIDEO' && getComputedStyle(n).visibility === 'visible');
  let l = Infinity, t = Infinity, r = -Infinity, b = -Infinity;
  for (const n of seen) {
    const q = n.getBoundingClientRect();
    if (!q.width && !q.height) continue;
    l = Math.min(l, q.left); t = Math.min(t, q.top); r = Math.max(r, q.right); b = Math.max(b, q.bottom);
  }
  l = Math.max(0, Math.floor(l) - 90); t = Math.max(0, Math.floor(t) - 90); r = Math.min(innerWidth, Math.ceil(r) + 90); b = Math.min(innerHeight, Math.ceil(b) + 90);
  if (!(r > l && b > t)) return ok(null);
  seen.forEach((n) => n.setAttribute('data-tk-alone', ''));
  el.setAttribute('data-tk-dress', el.getAttribute('style') || '');
  for (const k in style) el.style.setProperty(k, style[k], 'important');
  const only = document.createElement('style');
  only.id = 'tk-alone';
  only.textContent = 'html,body{background:transparent !important}*{visibility:hidden !important;transition:none !important}[data-tk-alone]{visibility:visible !important}';
  document.head.append(only);
  requestAnimationFrame(() => requestAnimationFrame(() => ok(JSON.stringify([l, t, r - l, b - t]))));
}))(%d, %s)`

const deckAloneDone = `(() => {
  document.getElementById('tk-alone')?.remove();
  document.querySelectorAll('[data-tk-alone]').forEach((n) => n.removeAttribute('data-tk-alone'));
  document.querySelectorAll('[data-tk-dress]').forEach((n) => { n.setAttribute('style', n.getAttribute('data-tk-dress')); n.removeAttribute('data-tk-dress'); });
  return true;
})()`

// deckActorsOver are the numbered elements that lie over a video of the page.
const deckActorsOver = `(() => {
  const reach = document.createElement('style');
  reach.textContent = '*{pointer-events:auto !important}';
  document.head.append(reach);
  const out = new Set();
  for (const video of document.querySelectorAll('video')) {
    const b = video.getBoundingClientRect();
    for (let x = 0; x < 12; x++) for (let y = 0; y < 8; y++) {
      const list = document.elementsFromPoint(b.left + (b.width * (x + 0.5)) / 12, b.top + (b.height * (y + 0.5)) / 8);
      for (const n of list.slice(0, Math.max(0, list.indexOf(video)))) {
        const by = n.closest('[data-tk-actor]');
        if (by && !by.contains(video)) out.add(Number(by.getAttribute('data-tk-actor')));
      }
    }
  }
  reach.remove();
  return JSON.stringify([...out]);
})()`

func (t *deckTab) evalJSON(expr string, out any) error {
	v, err := t.eval(expr)
	if err != nil {
		return err
	}
	raw, ok := v.(string)
	if !ok {
		return nil
	}
	return json.Unmarshal([]byte(raw), out)
}

func jsJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// seeThrough takes pictures of the page without the white under it until the call it gives back.
func (t *deckTab) seeThrough() (done func(), err error) {
	_, err = t.call("Emulation.setDefaultBackgroundColorOverride", map[string]any{"color": map[string]any{"r": 0, "g": 0, "b": 0, "a": 0}})
	return func() { _, _ = t.call("Emulation.setDefaultBackgroundColorOverride", map[string]any{}) }, err
}

func (t *deckTab) clip(x, y, w, h float64) ([]byte, error) {
	return t.picture(map[string]any{"format": "png", "optimizeForSpeed": true,
		"clip": map[string]any{"x": x, "y": y, "width": w, "height": h, "scale": 1}})
}

// alone is a picture of the i-th thing that moves, see-through around it, and its place on the slide's picture.
func (t *deckTab) alone(i int, style map[string]string, px float64) (im *img.RGBA, at img.Point, err error) {
	if style == nil {
		style = map[string]string{}
	}
	var box []float64
	if err := t.evalJSON(fmt.Sprintf(deckAlone, i, jsJSON(style)), &box); err != nil || len(box) != 4 {
		return nil, at, err
	}
	defer func() { _, _ = t.eval(deckAloneDone) }()
	done, err := t.seeThrough()
	defer done()
	if err != nil {
		return nil, at, err
	}
	raw, err := t.clip(box[0], box[1], box[2], box[3])
	if err != nil {
		return nil, at, err
	}
	pic, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, at, err
	}
	im = toRGBA(pic)
	painted := img.Rectangle{}
	for y := range im.Bounds().Dy() {
		row := im.Pix[y*im.Stride : y*im.Stride+4*im.Bounds().Dx()]
		from, to := -1, 0
		for x := 3; x < len(row); x += 4 {
			if row[x] > 1 {
				if from < 0 {
					from = x / 4
				}
				to = x/4 + 1
			}
		}
		if from >= 0 {
			painted = painted.Union(img.Rect(from, y, to, y+1))
		}
	}
	if painted.Empty() {
		return nil, at, nil
	}
	cut, _ := im.SubImage(painted).(*img.RGBA)
	return cut, img.Pt(int(math.Round(box[0]*px)), int(math.Round(box[1]*px))), nil
}

// newer is what of a picture was not there in the one before, for a line that is drawn piece by piece.
func newer(now, was *img.RGBA) *img.RGBA {
	out := img.NewRGBA(now.Bounds())
	for y := now.Rect.Min.Y; y < now.Rect.Max.Y; y++ {
		for x := now.Rect.Min.X; x < now.Rect.Max.X; x++ {
			if c := now.RGBAAt(x, y); c != was.RGBAAt(x, y) {
				out.SetRGBA(x, y, c)
			}
		}
	}
	return out
}

// unlike says whether two pictures of a slide differ to the eye. The soft edge of a line put together of pieces is a
// little harder than that of the whole line, so a point is another one only when none beside it is like it either.
func unlike(a, b *img.RGBA) bool {
	w, h := min(a.Rect.Dx(), b.Rect.Dx()), min(a.Rect.Dy(), b.Rect.Dy())
	near := func(i, j int) bool {
		for c := range 3 {
			if d := int(a.Pix[i+c]) - int(b.Pix[j+c]); d > 40 || d < -40 {
				return false
			}
		}
		return true
	}
	n := 0
	for y := range h {
		for x := range w {
			i := y*a.Stride + 4*x
			if near(i, y*b.Stride+4*x) {
				continue
			}
			found := false
			for v := max(0, y-1); v <= min(h-1, y+1) && !found; v++ {
				for u := max(0, x-1); u <= min(w-1, x+1) && !found; u++ {
					found = near(i, v*b.Stride+4*u)
				}
			}
			if !found {
				n++
			}
		}
	}
	return n > w*h/4000
}

// deckWord is the look of a run of words at a step: its colour, and how much it is seen (0: not there yet).
type deckWord struct {
	C string  `json:"c"`
	A float64 `json:"a"`
}

// deckTaken is a slide taken apart.
type deckTaken struct {
	base   []byte
	layers []pptxImage
	words  [][]deckWord // of each step, from the slide's opening
}

// takeApart takes the slide's picture apart by its moments: the slide as it is before anything comes, what comes in when
// it opens, and what each click adds. k is the scale of the slide's boxes, w and h the size of the slides in the
// board's pixels.
func (t *deckTab) takeApart(m deckMotion, there []bool, steps int, sl deckSlideSrc, k, w, h float64) (out deckTaken, err error) {
	ofMoment := func(want func(int) bool) []int {
		list := []int{}
		for i, tr := range m.tracks {
			if there[i] && want(tr.Moment) {
				list = append(list, i)
			}
		}
		return list
	}
	var over []int
	if len(m.tracks) > 0 {
		if err := t.evalJSON(deckActorsOver, &over); err != nil {
			return out, err
		}
	}
	shot := func(hidden []int) ([]byte, *img.RGBA, error) {
		if _, err := t.eval(fmt.Sprintf(deckHide, jsJSON(hidden))); err != nil {
			return nil, nil, err
		}
		// The first picture is the slide's own and goes into the file; the others are looked at.
		take := t.quickPNG
		if out.base == nil {
			take = t.png
		}
		pic, err := take()
		if err != nil {
			return nil, nil, err
		}
		im, err := png.Decode(bytes.NewReader(pic))
		if err != nil {
			return nil, nil, err
		}
		return pic, toRGBA(im), nil
	}
	var px float64 // of a picture for one of the board
	put := func(im *img.RGBA, at img.Rectangle, name string, step int, e *pptxEffect, above bool) error {
		var b bytes.Buffer
		if err := png.Encode(&b, im); err != nil {
			return err
		}
		out.layers = append(out.layers, pptxImage{X: float64(at.Min.X) / px * k, Y: float64(at.Min.Y) / px * k, W: float64(at.Dx()) / px * k, H: float64(at.Dy()) / px * k,
			Ext: "png", Data: b.Bytes(), Name: name, Step: step, Enter: e, Over: above})
		return nil
	}
	patch := func(was, now *img.RGBA, name string, step int, e *pptxEffect) error {
		at := changed(was, now)
		if at.Empty() {
			return nil
		}
		cut, _ := now.SubImage(at).(*img.RGBA)
		return put(cut, at, name, step, e, false)
	}
	var before *img.RGBA
	for n := range min(steps, pptxStagesMax) + 1 {
		// Overflow shares the last click. Take the final state so those layers aren't dropped.
		at := n
		if n == pptxStagesMax {
			at = steps
		}
		if _, err := t.step(at, true); err != nil {
			return out, err
		}
		if _, err := t.eval(fmt.Sprintf(deckHide, "[]")); err != nil {
			return out, err
		}
		var words []deckWord
		if err := t.evalJSON("JSON.stringify(window.__tkWords ? window.__tkWords() : [])", &words); err != nil {
			return out, err
		}
		out.words = append(out.words, words)
		mine, later := ofMoment(func(v int) bool { return v == n }), ofMoment(func(v int) bool { return v > n })
		pic, ground, err := shot(append(slices.Clone(mine), later...))
		if err != nil {
			return out, err
		}
		if n == 0 {
			out.base, px = pic, float64(ground.Bounds().Dx())/float64(sl.W)
		} else {
			ms := m.turn(n)
			if err := patch(before, ground, fmt.Sprintf("Step %d", n), n, &pptxEffect{DurMs: ms, FadeMs: ms}); err != nil {
				return out, err
			}
		}
		before = ground
		if len(mine) == 0 {
			continue
		}
		_, whole, err := shot(later)
		if err != nil {
			return out, err
		}
		if _, err := t.eval(fmt.Sprintf(deckHide, "[]")); err != nil {
			return out, err
		}
		from := len(out.layers)
		made := img.NewRGBA(ground.Bounds())
		copy(made.Pix, ground.Pix)
		for _, i := range mine {
			tr, above := m.tracks[i], slices.Contains(over, i)
			looks := tr.Flips
			if len(looks) == 0 {
				looks = []deckFlip{{}}
			}
			var was *img.RGBA
			for f, look := range looks {
				im, off, err := t.alone(i, look.Style, px)
				if err != nil {
					return out, err
				}
				if im == nil {
					continue
				}
				at := im.Bounds().Add(off)
				full := im
				if was != nil {
					im = newer(im, was)
				}
				was = full
				e := tr.effect([4]float64{float64(at.Min.X) / px, float64(at.Min.Y) / px, float64(at.Dx()) / px, float64(at.Dy()) / px}, w, h)
				name := fmt.Sprintf("Motion %d", i+1)
				if len(tr.Flips) > 0 {
					e, name = &pptxEffect{DelayMs: int(look.T), DurMs: 1}, fmt.Sprintf("Motion %d, %d", i+1, f+1)
				}
				if err := put(im, at, name, n, e, above); err != nil {
					return out, err
				}
				draw.Draw(made, at, im, im.Bounds().Min, draw.Over)
			}
		}
		if unlike(made, whole) {
			// Something blends with what is under it, or is covered by what stands still: it comes in with its ground, where
			// it is, one after another.
			out.layers = out.layers[:from]
			slices.SortStableFunc(mine, func(a, b int) int { return int(m.tracks[a].Points[0].T - m.tracks[b].Points[0].T) })
			was := ground
			for j, i := range mine {
				_, now, err := shot(append(slices.Clone(mine[j+1:]), later...))
				if err != nil {
					return out, err
				}
				e := m.tracks[i].effect([4]float64{0, 0, w, h}, w, h)
				ms := max(e.FadeMs, min(e.DurMs, pptxStepFadeMs))
				if err := patch(was, now, fmt.Sprintf("Motion %d", i+1), n, &pptxEffect{DelayMs: e.DelayMs, DurMs: ms, FadeMs: ms}); err != nil {
					return out, err
				}
				was = now
			}
		}
		before = whole
	}
	_, err = t.eval(fmt.Sprintf(deckHide, "[]"))
	return out, err
}

// turn is how long the changes of a click take.
func (m deckMotion) turn(n int) int {
	if n < len(m.turnMs) && m.turnMs[n] > 0 {
		return m.turnMs[n]
	}
	return pptxStepFadeMs
}

func toRGBA(im img.Image) *img.RGBA {
	if r, ok := im.(*img.RGBA); ok {
		return r
	}
	out := img.NewRGBA(img.Rect(0, 0, im.Bounds().Dx(), im.Bounds().Dy()))
	draw.Draw(out, out.Bounds(), im, im.Bounds().Min, draw.Src)
	return out
}

// changed is the box of what differs between two pictures of the same size.
func changed(a, b *img.RGBA) img.Rectangle {
	if a.Bounds() != b.Bounds() {
		return b.Bounds()
	}
	box := img.Rectangle{}
	w := a.Bounds().Dx()
	for y := range a.Bounds().Dy() {
		ra, rb := a.Pix[y*a.Stride:y*a.Stride+4*w], b.Pix[y*b.Stride:y*b.Stride+4*w]
		if bytes.Equal(ra, rb) {
			continue
		}
		from, to := 0, w
		for from < w && bytes.Equal(ra[4*from:4*from+4], rb[4*from:4*from+4]) {
			from++
		}
		for to > from && bytes.Equal(ra[4*to-4:4*to], rb[4*to-4:4*to]) {
			to--
		}
		box = box.Union(img.Rect(from, y, to, y+1))
	}
	return box
}

// deckOver leaves on the page only what lies over one of its videos (a shade, a badge, a frame), to be laid over the
// video in the file as well. It says whether there is anything.
const deckOver = `((i) => {
  const video = document.querySelectorAll('video')[i];
  if (!video) return false;
  const reach = document.createElement('style');
  reach.textContent = '*{pointer-events:auto !important}';
  document.head.append(reach);
  const b = video.getBoundingClientRect(), over = new Set();
  for (let x = 0; x < 12; x++) for (let y = 0; y < 8; y++) {
    const list = document.elementsFromPoint(b.left + (b.width * (x + 0.5)) / 12, b.top + (b.height * (y + 0.5)) / 8);
    const at = list.indexOf(video);
    list.slice(0, Math.max(0, at)).forEach((n) => { if (!n.contains(video)) over.add(n); });
  }
  reach.remove();
  if (!over.size) return false;
  const seen = [...over].flatMap((n) => [n, ...n.querySelectorAll('*')]).filter((n) => getComputedStyle(n).visibility === 'visible' && n.tagName !== 'VIDEO' &&
    !(n.closest('[data-tk-actor]') && !n.closest('[data-tk-actor]').contains(video)));
  seen.forEach((n) => n.setAttribute('data-tk-over', ''));
  const only = document.createElement('style');
  only.id = 'tk-only-over';
  only.textContent = 'html,body{background:transparent !important}*{visibility:hidden !important;transition:none !important}[data-tk-over]{visibility:visible !important}';
  document.head.append(only);
  return true;
})(%d)`

const deckOverDone = `(() => {
  document.getElementById('tk-only-over')?.remove();
  document.querySelectorAll('[data-tk-over]').forEach((n) => n.removeAttribute('data-tk-over'));
  return true;
})()`

// takeOver is a see-through picture of what lies over the i-th video of the page, in the box the video is seen in.
func takeOver(tab *deckTab, i int, v deckVideoDOM, k float64) (pptxImage, bool, error) {
	found, err := tab.eval(fmt.Sprintf(deckOver, i))
	if err != nil || found != true {
		return pptxImage{}, false, err
	}
	defer func() { _, _ = tab.eval(deckOverDone) }()
	done, err := tab.seeThrough()
	defer done()
	if err != nil {
		return pptxImage{}, false, err
	}
	raw, err := tab.clip(v.X, v.Y, v.W, v.H)
	if err != nil {
		return pptxImage{}, false, err
	}
	im, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return pptxImage{}, false, err
	}
	// The words over a video are text boxes already: often nothing else is there.
	if px := toRGBA(im).Pix; !slices.ContainsFunc(px, func(b byte) bool { return b != 0 }) {
		return pptxImage{}, false, nil
	}
	return pptxImage{X: v.X * k, Y: v.Y * k, W: v.W * k, H: v.H * k, Ext: "png", Data: raw, Name: "Over the video", Over: true}, true, nil
}

// edgeColor is the colour of the corner of a slide's picture, for the bands beside a slide of another shape.
func edgeColor(pic []byte) string {
	im, err := png.Decode(bytes.NewReader(pic))
	if err != nil {
		return ""
	}
	c, _ := color.NRGBAModel.Convert(im.At(im.Bounds().Min.X, im.Bounds().Min.Y)).(color.NRGBA)
	return fmt.Sprintf("%02X%02X%02X", c.R, c.G, c.B)
}

// deckPageLink is the slide a link inside the deck opens, from 1; 0 when it is no slide of it. from is the board the
// link is on.
func deckPageLink(slides []deckSlideSrc, from, href string) int {
	href, _, _ = strings.Cut(strings.SplitN(href, "?", 2)[0], "#")
	name, byPage := strings.CutPrefix(href, "sinopia:page/")
	name, err := url.PathUnescape(name)
	if err != nil {
		return 0
	}
	for i, sl := range slides {
		if byPage && (sl.Title == name || sl.Path == name || strings.TrimSuffix(sl.Path, ".dc.html") == name) ||
			!byPage && sl.Path == path.Join(path.Dir(from), name) {
			return i + 1
		}
	}
	return 0
}

// pptxLosses gathers what a presentation cannot keep, to be said to the person in one line for each kind.
type pptxLosses struct {
	videos, steps, fonts []string
	shapes               bool
}

func (l pptxLosses) tell(run DeckExportRun, used pptxFontUse, embedded []pptxEmbeddedFont) {
	if run.Note == nil {
		return
	}
	some := func(names []string) string {
		if len(names) > deckNotesMax {
			names = append(slices.Clone(names[:deckNotesMax]), "…")
		}
		return strings.Join(names, ", ")
	}
	if len(l.videos) > 0 {
		run.Note(locale.Pick("video left as a still picture: ", "видео осталось кадром: ") + some(l.videos))
	}
	if len(l.steps) > 0 {
		run.Note(locale.Pick("too many steps or animations, some shown at once: ", "слишком много шагов или анимаций, часть показана сразу: ") + some(l.steps))
	}
	if l.shapes {
		run.Note(locale.Pick("slides of another shape have bands at their sides", "у слайдов других пропорций поля по краям"))
	}
	if len(l.fonts) > 0 {
		run.Note(locale.Pick("fonts not whole in the file, some letters look different: ", "шрифты вошли в файл не целиком, часть букв будет другой: ") + some(l.fonts))
	}
	var fonts []string
	for f := range used {
		if !slices.ContainsFunc(embedded, func(e pptxEmbeddedFont) bool { return strings.EqualFold(e.Family, f) }) && !officeFonts[strings.ToLower(f)] {
			fonts = append(fonts, f)
		}
	}
	if len(fonts) > 0 {
		slices.Sort(fonts)
		run.Note(locale.Pick("fonts not in the file, PowerPoint puts others where they are not installed: ",
			"шрифтов нет в файле, без них на компьютере PowerPoint подставит другие: ") + some(fonts))
	}
}

// officeFonts are the fonts PowerPoint has everywhere.
var officeFonts = map[string]bool{"arial": true, "times new roman": true, "courier new": true, "georgia": true, "verdana": true,
	"tahoma": true, "trebuchet ms": true, "calibri": true, "cambria": true, "consolas": true, "helvetica": true}
