package design

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	img "image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// What a slide shows step by step, and what lies over its videos. The picture under a slide is flat, so a card that
// comes on a click is cut out of it: the slide is taken once for every step, and what a step changes is a picture of
// its own that PowerPoint brings in on that click, with the words of the card over it.

// pptxStagesMax is how many steps of a slide are taken apart; each costs one more picture of the slide.
const pptxStagesMax = 24

// pptxStage is a moment of a slide: a click (Step > 0), or an entrance after DelayMs when the slide opens.
type pptxStage struct {
	Step    int `json:"step"`
	DelayMs int `json:"delayMs"`
}

// deckStages finds the moments of the slide in their order and marks what comes in at each. Everything that moves by
// itself is stopped, so that two pictures of the slide differ by the step alone.
const deckStages = `(() => {
  document.querySelectorAll('video').forEach((v) => v.pause());
  (document.getAnimations ? document.getAnimations() : []).forEach((a) => a.pause());
  const found = new Map();
  for (const el of document.querySelectorAll('[data-step],[data-motion]')) {
    const by = el.closest('[data-step]');
    const n = by ? parseInt(by.getAttribute('data-step'), 10) : 0;
    const step = n > 0 && n <= 200 ? n : 0;
    if (!step && !el.hasAttribute('data-motion')) continue;
    const d = step ? 0 : parseInt(el.getAttribute('data-delay'), 10);
    const delayMs = d > 0 && d <= 20 ? d * 120 : 0;
    const key = step * 1e5 + delayMs;
    if (!found.has(key)) found.set(key, { step, delayMs, els: [] });
    found.get(key).els.push(el);
  }
  const stages = [...found.entries()].sort((a, b) => a[0] - b[0]).map((e) => e[1]);
  stages.forEach((s, i) => s.els.forEach((el) => el.setAttribute('data-tk-stage', String(i + 1))));
  return JSON.stringify(stages.map(({ step, delayMs }) => ({ step, delayMs })));
})()`

// deckStageAt shows the slide as it is after its first n moments.
const deckStageAt = `((n) => new Promise((ok) => {
  document.querySelectorAll('[data-tk-stage]').forEach((el) => {
    if (!el.hasAttribute('data-tk-style')) el.setAttribute('data-tk-style', el.getAttribute('style') || '');
    el.setAttribute('style', el.getAttribute('data-tk-style'));
    if (Number(el.getAttribute('data-tk-stage')) <= n) return;
    el.style.setProperty('transition', 'none', 'important');
    el.style.setProperty('opacity', '0', 'important');
  });
  requestAnimationFrame(() => requestAnimationFrame(() => ok(true)));
}))(%d)`

// takeStages takes the slide's picture apart by its moments: the picture of the slide before the first of them, and
// what each adds. full is the whole slide; k is the scale of the slide's boxes.
func takeStages(tab *deckTab, full []byte, w int, k float64) (base []byte, layers []pptxImage, tooMany bool, err error) {
	v, err := tab.eval(deckStages)
	if err != nil {
		return nil, nil, false, err
	}
	var stages []pptxStage
	raw, _ := v.(string)
	if err := json.Unmarshal([]byte(raw), &stages); err != nil {
		return nil, nil, false, err
	}
	if len(stages) == 0 || len(stages) > pptxStagesMax {
		return full, nil, len(stages) > 0, nil
	}
	// The whole slide is taken again: the pictures compared must all be of the slide standing still.
	shot := func(n int) ([]byte, *img.RGBA, error) {
		if _, err := tab.eval(fmt.Sprintf(deckStageAt, n)); err != nil {
			return nil, nil, err
		}
		pic, err := tab.png()
		if err != nil {
			return nil, nil, err
		}
		im, err := png.Decode(bytes.NewReader(pic))
		if err != nil {
			return nil, nil, err
		}
		return pic, toRGBA(im), nil
	}
	_, after, err := shot(len(stages))
	if err != nil {
		return nil, nil, false, err
	}
	for i := len(stages) - 1; i >= 0; i-- {
		pic, before, err := shot(i)
		if err != nil {
			return nil, nil, false, err
		}
		base = pic
		if at := changed(before, after); !at.Empty() {
			var b bytes.Buffer
			if err := png.Encode(&b, after.SubImage(at)); err != nil {
				return nil, nil, false, err
			}
			px := float64(w) / float64(after.Bounds().Dx()) * k
			layers = append(layers, pptxImage{
				X: float64(at.Min.X) * px, Y: float64(at.Min.Y) * px, W: float64(at.Dx()) * px, H: float64(at.Dy()) * px,
				Ext: "png", Data: b.Bytes(), Name: fmt.Sprintf("Step %d", i+1), Step: stages[i].Step, Motion: "fade", DelayMs: stages[i].DelayMs,
			})
		}
		after = before
	}
	slices.Reverse(layers)
	_, err = tab.eval(fmt.Sprintf(deckStageAt, len(stages)))
	return base, layers, false, err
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
  const seen = [...over].flatMap((n) => [n, ...n.querySelectorAll('*')]).filter((n) => getComputedStyle(n).visibility === 'visible' && n.tagName !== 'VIDEO');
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
	defer func() {
		_, _ = tab.call("Emulation.setDefaultBackgroundColorOverride", map[string]any{})
		_, _ = tab.eval(deckOverDone)
	}()
	if _, err := tab.call("Emulation.setDefaultBackgroundColorOverride", map[string]any{"color": map[string]any{"r": 0, "g": 0, "b": 0, "a": 0}}); err != nil {
		return pptxImage{}, false, err
	}
	r, err := tab.callLong("Page.captureScreenshot", map[string]any{"format": "png",
		"clip": map[string]any{"x": v.X, "y": v.Y, "width": v.W, "height": v.H, "scale": 1}})
	if err != nil {
		return pptxImage{}, false, err
	}
	data, _ := r["data"].(string)
	raw, err := base64.StdEncoding.DecodeString(data)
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
	return pptxImage{X: v.X * k, Y: v.Y * k, W: v.W * k, H: v.H * k, Ext: "png", Data: raw, Name: "Over the video", Step: v.Step, Over: true}, true, nil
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
		run.Note(locale.Pick("too many steps, shown at once: ", "слишком много шагов, показано сразу: ") + some(l.steps))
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
