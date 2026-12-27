package design

import (
	"encoding/xml"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// effectOn is an effect of a slide as its timing tells it.
type effectOn struct {
	click, delay int
	class, node  string
	target       string // the name of the shape, or its words
	attrs        []string
	filters      []string
	cmd, color   string
}

var shapeOf = regexp.MustCompile(`(?s)<p:(?:pic|sp)>.*?</p:(?:pic|sp)>`)

// effectsOf reads the effects of a slide in their order. The clicks are counted by the groups that wait for one.
func effectsOf(t *testing.T, slide string) []effectOn {
	t.Helper()
	names := map[string]string{}
	for _, s := range shapeOf.FindAllString(slide, -1) {
		id := regexp.MustCompile(`<p:cNvPr id="(\d+)" name="([^"]*)"`).FindStringSubmatch(s)
		names[id[1]] = id[2]
		if words := linesOf(s); len(words) > 0 && words[0] != "" {
			names[id[1]] = words[0]
		}
	}
	var out []effectOn
	click, inNode, attr := 0, 0, false
	d := xml.NewDecoder(strings.NewReader(slide))
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := tok.(xml.CharData); ok && attr && len(out) > 0 {
			out[len(out)-1].attrs = append(out[len(out)-1].attrs, string(s))
		}
		attr = false
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		get := func(name string) string {
			for _, a := range el.Attr {
				if a.Name.Local == name {
					return a.Value
				}
			}
			return ""
		}
		if el.Name.Local == "video" {
			inNode = 0 // the media of the slide are past its effects
		}
		switch el.Name.Local {
		case "cTn":
			if class := get("presetClass"); class != "" {
				inNode = 1
				if get("nodeType") == "clickEffect" {
					click++
				}
				out = append(out, effectOn{click: click, class: class, node: get("nodeType"), delay: -1})
			}
		case "cond":
			if inNode == 1 && out[len(out)-1].delay < 0 {
				out[len(out)-1].delay, _ = strconv.Atoi(get("delay"))
			}
		case "spTgt":
			if inNode == 1 {
				out[len(out)-1].target = names[get("spid")]
			}
		case "attrName":
			attr = inNode == 1
		case "animEffect":
			out[len(out)-1].filters = append(out[len(out)-1].filters, get("filter"))
		case "cmd":
			out[len(out)-1].cmd = get("cmd")
		case "srgbClr":
			if inNode == 1 {
				out[len(out)-1].color = get("val")
			}
		}
	}
}

func TestPPTXPlaysAsTheBoardDoes(t *testing.T) {
	ff := DeckFFmpeg()
	if ff == "" {
		t.Skip("no ffmpeg on this machine")
	}
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `<style>
.now{color:#112233}.now:has(~ [data-step="2"][data-step-on]){color:#99aabb}
@media (prefers-reduced-motion:no-preference){
@keyframes rise{from{opacity:0;transform:translateY(54px)}} .rise{animation:rise 400ms 500ms linear both}
@keyframes open{from{clip-path:inset(0 100% 0 0)}to{clip-path:inset(0 0 0 0)}} .open{animation:open 600ms 300ms linear both}
@keyframes draw{from{stroke-dashoffset:1}to{stroke-dashoffset:0}} [data-step-on] .draw{animation:draw 800ms 100ms linear both}
@keyframes turn{to{transform:translateX(300px)}} .loop{animation:turn 1s linear infinite}
}</style>
<h1 class="a now" style="left:80px;top:20px;margin:0">Мы готовим<br>письмо</h1>
<div class="a rise" style="left:80px;top:300px;width:400px;height:200px;background:#f00">Карточка</div>
<div class="a open" style="left:80px;top:600px;width:400px;height:100px;background:#0a0"></div>
<div class="a" style="left:80px;top:800px;width:600px;height:200px;background:#eee;overflow:hidden"><div class="loop" style="width:200px;height:200px;background:#00f"></div></div>
<video class="a" src="clip.mp4" autoplay muted playsinline style="left:1200px;top:100px;width:320px;height:180px"></video>
<p class="a" data-step="1" style="left:700px;top:300px">Первый шаг</p>
<div class="a" data-step="2" style="left:700px;top:500px;width:800px;height:300px">Второй шаг
<svg width="600" height="200" style="position:absolute;left:100px;top:80px"><path class="draw" pathLength="1" stroke-dasharray="1" fill="none" stroke="#f0f" stroke-width="12" d="M20 100H580"/></svg></div>
<i data-transition="fade"></i></body></html>`}, nil)
	clip := filepath.Join(l.ProjectDir("demo"), "clip.mp4")
	if out, err := exec.Command(ff, "-v", "error", "-f", "lavfi", "-i", "testsrc=size=320x180:rate=12:duration=1", "-pix_fmt", "yuv420p", clip).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	j, raw := exported(t, l, DeckExportPPTX, "")
	if j.Note != "" {
		t.Errorf("the export says it lost something: %s", j.Note)
	}
	slide, _, parts := slidesOf(t, raw, "1")
	if !strings.Contains(slide, `p14:dur="380"><p:fade/></p:transition>`) {
		t.Error("the slide has not the transition its board asks for")
	}
	if strings.Contains(slide, "127.0.0.1") {
		t.Error("the slide depends on the server it was made at")
	}
	videos := 0
	for name := range parts {
		if strings.HasSuffix(name, ".mp4") {
			videos++
		}
	}
	if videos != 2 {
		t.Errorf("%d videos: the clip and the loop are two", videos)
	}
	if n := strings.Count(slide, `repeatCount="indefinite"`); n != 1 {
		t.Errorf("%d videos go round", n)
	}
	if lines := linesOf(slide); !slices.Contains(lines, "Мы готовим|письмо") {
		t.Errorf("the lines of the heading: %q", lines)
	}

	all := effectsOf(t, slide)
	near := func(got, want int) bool { return got >= want-40 && got <= want+40 }
	find := func(what string, ok func(effectOn) bool) effectOn {
		t.Helper()
		for _, e := range all {
			if ok(e) {
				return e
			}
		}
		t.Errorf("nothing on the slide is %s in %+v", what, all)
		return effectOn{}
	}
	if n := all[len(all)-1].click; n != 2 {
		t.Errorf("%d clicks to the last state", n)
	}
	started := 0
	for _, e := range all {
		if e.cmd == "playFrom(0.0)" && e.click == 0 && e.node == "withEffect" {
			started++
		}
	}
	if started != 2 {
		t.Errorf("%d videos start by themselves, from their beginning", started)
	}
	find("the card that rises, with its words", func(e effectOn) bool {
		return e.click == 0 && e.target == "Карточка" && near(e.delay, 500) && slices.Contains(e.attrs, "ppt_y") && slices.Contains(e.filters, "fade")
	})
	find("the picture of that card", func(e effectOn) bool {
		return e.click == 0 && strings.HasPrefix(e.target, "Motion") && near(e.delay, 500) && slices.Contains(e.attrs, "ppt_y")
	})
	find("the bar uncovered from its left", func(e effectOn) bool {
		return e.click == 0 && near(e.delay, 300) && slices.Contains(e.filters, "wipe(left)")
	})
	find("the first step", func(e effectOn) bool { return e.click == 1 && e.class == "entr" && e.target == "Первый шаг" })
	find("the second step", func(e effectOn) bool { return e.click == 2 && e.class == "entr" && e.target == "Второй шаг" })
	find("the heading that turns grey", func(e effectOn) bool {
		return e.click == 2 && e.class == "emph" && e.target == "Мы готовим|письмо" && e.color == "99AABB"
	})
	var line []int
	for _, e := range all {
		if e.click == 2 && strings.HasPrefix(e.target, "Motion") && strings.Contains(e.target, ", ") {
			line = append(line, e.delay)
		}
	}
	if len(line) < 6 || !slices.IsSorted(line) || !near(line[0], 100) || line[len(line)-1] < 700 {
		t.Errorf("the line is drawn at %v", line)
	}
}

func TestPPTXMotionGoesWithTheWhole(t *testing.T) {
	// A card of 200 by 100 in the middle of a board of 1000 by 500 grows from a half, in 400 ms after 100.
	tr := deckTrack{Last: 400, Points: []deckPose{
		{T: 0, X: 500, Y: 250, W: 100, H: 50}, {T: 100, X: 500, Y: 250, W: 100, H: 50}, {T: 300, X: 500, Y: 250, W: 150, H: 75, O: 0.5},
		{T: 500, X: 500, Y: 250, W: 200, H: 100, O: 1}, {T: 501, X: 500, Y: 250, W: 200, H: 100, O: 1},
	}}
	e := tr.effect([4]float64{400, 200, 200, 100}, 1000, 500)
	if e.DelayMs != 100 || e.DurMs != 400 || e.FadeMs != 400 || e.Shown {
		t.Errorf("effect = %+v", e)
	}
	if m := e.Moves[0]; m.DX != 0 || m.DY != 0 || m.SX != 0.5 || m.SY != 0.5 {
		t.Errorf("the card starts at %+v", m)
	}
	// A word at the card's left end is nearer to its middle while the card is small.
	word := tr.effect([4]float64{400, 240, 20, 20}, 1000, 500)
	if m := word.Moves[0]; m.DX != 0.045 || m.DY != 0 || m.SX != 0.5 {
		t.Errorf("the word starts at %+v", m)
	}
	if m := word.Moves[len(word.Moves)-1]; m != (pptxMove{At: 1, SX: 1, SY: 1}) {
		t.Errorf("the word stays at %+v", m)
	}
}

func TestPPTXHasNoEmptyEffects(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `<style>@keyframes hair{from{transform:translateX(.5px)}}
@media (prefers-reduced-motion:no-preference){.hair{animation:hair 300ms both}}</style>
<div class="a hair" style="left:80px;top:300px;width:400px;height:200px;background:#f00">Card</div></body></html>`}, nil)
	_, raw := exported(t, l, DeckExportPPTX, "")
	slide, _, _ := slidesOf(t, raw, "1")
	if strings.Contains(slide, "<p:timing>") {
		t.Errorf("what moves by a hair has an effect: %+v", effectsOf(t, slide))
	}
}

func TestBoardOpenedAnewIsAnErrorAtOnce(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `Card</body></html>`}, nil)
	sh, done, err := l.exportShooter(t.Context(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	tab, err := sh.tab()
	if err != nil {
		t.Fatal(err)
	}
	slides, err := l.deckSlides("demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := tab.player(t.Context(), slides[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := tab.open(t.Context(), slides[0], 1); err != nil {
		t.Fatal(err)
	}
	if v, err := tab.eval(`(async () => 'still ' + document.body.textContent.trim())()`); err != nil || v != "still Card" {
		t.Fatalf("a promise of the board gives %v, %v", v, err)
	}
	began := time.Now()
	_, err = tab.eval(`(location.reload(), new Promise(() => {}))`)
	if err == nil || !strings.Contains(err.Error(), "opened anew") || time.Since(began) > 5*time.Second {
		t.Errorf("after %s: %v", time.Since(began), err)
	}
	prev := deckFrameWait
	deckFrameWait = 100 * time.Millisecond
	defer func() { deckFrameWait = prev }()
	if _, err := tab.open(t.Context(), slides[0], 1); err != nil {
		t.Fatal(err)
	}
	if _, err = tab.eval(`new Promise(() => {})`); err == nil || !strings.Contains(err.Error(), "does not answer") {
		t.Errorf("a board that is silent: %v", err)
	}
}
