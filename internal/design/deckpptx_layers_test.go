package design

import (
	"bytes"
	"encoding/base64"
	img "image"
	"image/color"
	"image/png"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// slidesOf are the slides of a presentation as their XML with the relationships they name.
func slidesOf(t *testing.T, raw []byte, n string) (slide, rels string, parts map[string][]byte) {
	t.Helper()
	parts = unzipAll(t, raw)
	return string(parts["ppt/slides/slide"+n+".xml"]), string(parts["ppt/slides/_rels/slide"+n+".xml.rels"]), parts
}

var slideText = regexp.MustCompile(`<a:t>([^<]*)</a:t>|<a:br>`)

// linesOf are the lines of every text box of a slide: "a|b" is a box of two lines.
func linesOf(slide string) []string {
	var out []string
	for _, sp := range strings.Split(slide, "<p:sp>")[1:] {
		var b strings.Builder
		for _, m := range slideText.FindAllStringSubmatch(sp, -1) {
			if m[0] == "<a:br>" {
				b.WriteString("|")
			} else {
				b.WriteString(m[1])
			}
		}
		out = append(out, b.String())
	}
	return out
}

const layersHead = `<!doctype html><html><head><meta charset="utf-8"><style>html,body{margin:0;background:#fff;font:36px/50px Arial}
.a{position:absolute}</style></head><body>`

func TestPPTXTextIsWhatTheBoardShows(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `
<style>.p::before{content:"→ "}.in b::before{content:"*"}</style>
<ul class="a" style="left:80px;top:20px"><li>Item</li></ul><p class="a p" style="left:600px;top:20px">Arrow</p>
<p class="a in" style="left:900px;top:20px">one <b>two</b> three</p>
<div class="a" style="left:80px;top:200px">Covered</div><div class="a" style="left:60px;top:180px;width:300px;height:100px;background:#00f"></div>
<div class="a" style="left:600px;top:200px;width:120px;overflow:hidden;white-space:nowrap">Cut by its box</div>
<div class="a" style="left:900px;top:200px;writing-mode:vertical-rl">Turned</div>
<div class="a" style="left:1200px;top:200px;rotate:-6deg">Tilted</div>
<div class="a" style="left:80px;top:400px;width:200px;text-indent:60px">First second third</div>
<div class="a" style="left:600px;top:400px;text-shadow:0 3px 4px #0a0">Shade</div>
<a class="a" style="left:900px;top:400px" href="https://example.com/x">Out</a><a class="a" style="left:1100px;top:400px" href="B.dc.html">In</a>
<a class="a" style="left:1300px;top:400px;width:90px;height:90px;background:#fc0" href="https://example.com/card"></a>
</body></html>`, "B.dc.html": layersHead + `<p>B</p></body></html>`}, nil)
	j, raw := exported(t, l, DeckExportPPTX, "")
	if j.State != DeckJobDone || j.Note != "" {
		t.Fatalf("job = %+v", j)
	}
	slide, rels, _ := slidesOf(t, raw, "1")
	got := strings.Join(linesOf(slide), "\n")
	for _, want := range []string{"Item", "Arrow", "one", "two three", "First|second third", "Shade", "Out", "In"} {
		if !strings.Contains("\n"+got+"\n", "\n"+want+"\n") {
			t.Errorf("no text box %q in\n%s", want, got)
		}
	}
	for _, not := range []string{"Covered", "Cut", "Turned", "Tilted"} {
		if strings.Contains(got, not) {
			t.Errorf("%q is a text box: it would show what the board hides", not)
		}
	}
	for _, want := range []string{`indent="381000"`, `<a:outerShdw `, `action="ppaction://hlinksldjump"`, `name="Link 1"`} {
		if !strings.Contains(slide, want) {
			t.Errorf("the slide lacks %s", want)
		}
	}
	for _, want := range []string{`Target="https://example.com/x" TargetMode="External"`, `Target="https://example.com/card" TargetMode="External"`, `Target="slide2.xml"`} {
		if !strings.Contains(rels, want) {
			t.Errorf("the slide's links lack %s", want)
		}
	}
}

func TestPPTXLosesNoTextOfACrowdedSlide(t *testing.T) {
	var b strings.Builder
	for i := range pptxMaxBoxes + 20 {
		b.WriteString(`<span class="a" style="left:` + strconv.Itoa(20+(i%20)*90) + `px;top:` + strconv.Itoa(i/20*60) + `px">x</span>`)
	}
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + b.String() + `</body></html>`}, nil)
	_, raw := exported(t, l, DeckExportPPTX, "")
	slide, _, parts := slidesOf(t, raw, "1")
	if n := len(linesOf(slide)); n != pptxMaxBoxes {
		t.Errorf("%d text boxes", n)
	}
	// What does not fit in the boxes is still in the picture: its last row is not blank.
	im, err := png.Decode(bytes.NewReader(parts["ppt/media/image1.png"]))
	if err != nil {
		t.Fatal(err)
	}
	k := im.Bounds().Dx() / 1920
	y, ink := (pptxMaxBoxes+19)/20*60, false
	for x := range im.Bounds().Dx() {
		for dy := range 50 * k {
			r, _, _, _ := im.At(x, y*k+dy).RGBA()
			ink = ink || r < 0x8000
		}
	}
	if !ink {
		t.Error("the texts past the limit are neither boxes nor in the picture")
	}
}

func TestPPTXStepsBringTheirCards(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `<h1 class="a">Steps</h1>
<div class="a" data-step="1" style="left:100px;top:300px;width:400px;height:200px;background:#f00"><p>One</p></div>
<div class="a" data-step="2" style="left:700px;top:300px;width:400px;height:200px;background:#0f0"><p>Two</p></div></body></html>`}, nil)
	_, raw := exported(t, l, DeckExportPPTX, "")
	slide, rels, parts := slidesOf(t, raw, "1")
	if n := strings.Count(slide, `nodeType="clickEffect"`); n != 2 {
		t.Errorf("%d clicks", n)
	}
	if n := strings.Count(rels, "../media/anim_1_"); n != 2 {
		t.Errorf("%d pictures of steps", n)
	}
	at := func(part string, x, y int) color.RGBA {
		im, err := png.Decode(bytes.NewReader(parts[part]))
		if err != nil {
			t.Fatal(err)
		}
		k := im.Bounds().Dx()
		if part == "ppt/media/image1.png" {
			k /= 1920
		} else {
			k /= 400
		}
		c, _ := color.RGBAModel.Convert(im.At(x*k, y*k)).(color.RGBA)
		return c
	}
	if c := at("ppt/media/image1.png", 450, 480); c != (color.RGBA{255, 255, 255, 255}) {
		t.Errorf("the card of the first step is in the slide's picture before its click: %v", c)
	}
	if c := at("ppt/media/anim_1_1.png", 350, 180); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("the first step brings %v", c)
	}
	if c := at("ppt/media/anim_1_2.png", 350, 180); c != (color.RGBA{0, 255, 0, 255}) {
		t.Errorf("the second step brings %v", c)
	}
}

func TestPPTXSlideIsAtRest(t *testing.T) {
	l := readyLibrary(t, map[string]string{"A.dc.html": layersHead + `<style>@keyframes in{from{opacity:0}}
@media (prefers-reduced-motion:no-preference){.in{animation:in 20s both}}</style>
<div class="a in" style="left:100px;top:300px;width:400px;height:200px;background:#f00">Card</div></body></html>`}, nil)
	_, raw := exported(t, l, DeckExportPPTX, "")
	slide, _, parts := slidesOf(t, raw, "1")
	if strings.Contains(slide, "<a:alpha ") || !strings.Contains(slide, "<a:t>Card</a:t>") {
		t.Error("the words are taken half faded in")
	}
	im, err := png.Decode(bytes.NewReader(parts["ppt/media/anim_1_1.png"]))
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := color.RGBAModel.Convert(im.At(im.Bounds().Dx()/2, im.Bounds().Dy()/2)).(color.RGBA); c != (color.RGBA{255, 0, 0, 255}) {
		t.Errorf("the card is taken half faded in: %v", c)
	}
}

func TestPPTXRecordsOnlyAnimationsWorthIt(t *testing.T) {
	if DeckFFmpeg() == "" {
		t.Skip("no ffmpeg on this machine")
	}
	board := func(over string) string {
		return layersHead + `<style>@keyframes go{to{transform:translateX(300px)}}
@media (prefers-reduced-motion:no-preference){.go{animation:go 1s linear infinite}}</style>
<div class="a" style="left:100px;top:300px;width:600px;height:300px;background:#eee;overflow:hidden"><div class="go" style="width:200px;height:200px;background:#f00"></div></div>` + over + `</body></html>`
	}
	l := readyLibrary(t, map[string]string{
		"A.dc.html": board(""), "B.dc.html": board(`<div class="a" style="inset:0;background:#fff">Dialog</div>`),
	}, nil)
	clips := func() (n int, note string) {
		j, raw := exported(t, l, DeckExportPPTX, "")
		_, _, parts := slidesOf(t, raw, "1")
		for name := range parts {
			if strings.HasSuffix(name, ".mp4") {
				n++
			}
		}
		return n, j.Note
	}
	if n, note := clips(); n != 1 || note != "" {
		t.Errorf("%d clips of one animation in sight, note %q", n, note)
	}
	prev := pptxAnimClipMaxTime
	pptxAnimClipMaxTime = 0
	defer func() { pptxAnimClipMaxTime = prev }()
	if n, note := clips(); n != 0 || !strings.HasSuffix(note, ": A") {
		t.Errorf("%d clips of an animation that takes too long, note %q", n, note)
	}
}

func TestDecodeWebPKeepsTheColours(t *testing.T) {
	// A field of 255, 241, 78.
	raw, err := base64.StdEncoding.DecodeString("UklGRjwAAABXRUJQVlA4IDAAAADQAQCdASoQABAAAMASJaACdLoB+AADsAD+/jh1/+5fP3L5+5fP/dRX/yU41xDp0AA=")
	if err != nil {
		t.Fatal(err)
	}
	im, err := decodeWebP(raw)
	if err != nil {
		t.Fatal(err)
	}
	r, g, b, _ := im.At(8, 8).RGBA()
	for i, d := range []int{int(r>>8) - 255, int(g>>8) - 241, int(b>>8) - 78} {
		if d < -3 || d > 3 {
			t.Errorf("channel %d is off by %d", i, d)
		}
	}
}

func TestPPTXKeepsASlideOfAnotherShapeWhole(t *testing.T) {
	var b bytes.Buffer
	deck := pptxDeck{W: 1920, H: 19000, Slides: []pptxSlide{{Picture: tinyPNG, At: [4]float64{10, 20, 30, 40}, Back: "0A0B0C"}}}
	if err := writePPTX(&b, deck); err != nil {
		t.Fatal(err)
	}
	slide, _, parts := slidesOf(t, b.Bytes(), "1")
	if !strings.Contains(slide, `<a:srgbClr val="0A0B0C"/>`) || strings.Contains(slide, `<a:off x="0" y="0"/><a:ext cx="12192000"`) {
		t.Errorf("slide = %s", slide)
	}
	// PowerPoint refuses a side over 56 inches.
	if pres := string(parts["ppt/presentation.xml"]); !strings.Contains(pres, `cy="51206400"`) {
		t.Errorf("presentation = %s", pres)
	}
}

func TestPPTXCutsPicturesAsTheBoardDoes(t *testing.T) {
	c := pptxCut{Crop: [4]float64{0.25, 0, 0.25, 0}, Radius: 40}
	if got := c.fill(); !strings.Contains(got, `<a:srcRect l="25000" t="0" r="25000" b="0"/>`) {
		t.Errorf("fill = %s", got)
	}
	if got := c.geometry(400, 200); !strings.Contains(got, `prst="roundRect"`) || !strings.Contains(got, `val 20000`) {
		t.Errorf("geometry = %s", got)
	}
	if got := (pptxCut{}).geometry(400, 200); !strings.Contains(got, `prst="rect"`) {
		t.Errorf("geometry = %s", got)
	}
}

func TestChanged(t *testing.T) {
	a, b := img.NewRGBA(img.Rect(0, 0, 9, 7)), img.NewRGBA(img.Rect(0, 0, 9, 7))
	if got := changed(a, b); !got.Empty() {
		t.Errorf("same pictures differ in %v", got)
	}
	b.Set(2, 1, color.Black)
	b.Set(6, 4, color.Black)
	if got := changed(a, b); got != img.Rect(2, 1, 7, 5) {
		t.Errorf("changed = %v", got)
	}
}

func TestDeckPageLink(t *testing.T) {
	slides := []deckSlideSrc{{Path: "a/One.dc.html", Title: "Один"}, {Path: "a/Two.dc.html", Title: "Два"}}
	for href, want := range map[string]int{"Two.dc.html": 2, "Two.dc.html#x": 2, "../a/One.dc.html?v=1": 1,
		"sinopia:page/%D0%94%D0%B2%D0%B0": 2, "sinopia:page/a/One": 1, "Three.dc.html": 0} {
		if got := deckPageLink(slides, "a/One.dc.html", href); got != want {
			t.Errorf("deckPageLink(%q) = %d, want %d", href, got, want)
		}
	}
}
