package design

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A harbour light and its reflection share a box. A second light, the recording and
// the key belong to the last reveal even though their inner markers have a lower number.
func TestPPTXHarbourReveals(t *testing.T) {
	ff := DeckFFmpeg()
	if ff == "" {
		t.Skip("no ffmpeg on this machine")
	}
	l := readyLibrary(t, map[string]string{
		"A.dc.html": layersHead + `<p>Outside the selection</p></body></html>`,
		"B.dc.html": layersHead + `<i data-transition="none"></i>
<main id="dc-root"><section data-transition="lift"><style>
.lamp{position:absolute;width:168px;height:104px;overflow:hidden;background:#134565}
@media (prefers-reduced-motion:no-preference){
 @keyframes beam{from{background:#134565}to{background:#ffbc28}}
 .lamp{animation:beam 600ms linear 80ms infinite}
 .reflection{animation:beam 300ms linear 90ms infinite;opacity:.5}
 .east{animation:beam 500ms linear 170ms infinite}
}
</style>
<h1 class="a" style="left:30px;top:10px">Северный створ<br>1 250 м</h1>
<div data-block="West" class="lamp" style="left:40px;top:350px">
 <div data-block="Reflection" class="lamp reflection"></div>
</div>
<p class="a" data-step="7" style="left:500px;top:30px">Глубина</p>
<section data-step="240">
 <div data-block="East" data-step="7" class="lamp east" style="left:400px;top:350px"></div>
 <video data-step="7" muted autoplay playsinline class="a" style="left:700px;top:300px;width:320px;height:180px">
  <source src="unused.not-video" type="video/x-unsupported">
  <source src="harbour.mp4" type="video/mp4">
 </video>
 <img data-step="7" alt="Buoy" class="a" src="buoy.gif" style="left:1100px;top:300px;width:96px;height:96px">
 <a data-step="7" class="a" href="https://example.com/harbour" style="left:1300px;top:300px;width:84px;height:84px;background:#023"></a>
</section>
</section></main></body></html>`,
	}, nil)
	dir := l.ProjectDir("demo")
	if err := os.WriteFile(filepath.Join(dir, "buoy.gif"), makeAnimatedGIF(t), 0o600); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(dir, "harbour.mp4")
	if out, err := exec.CommandContext(t.Context(), ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=1", "-threads", "1", "-pix_fmt", "yuv420p", clip).CombinedOutput(); err != nil {
		t.Fatalf("make local harbour clip: %v %s", err, out)
	}
	j, raw := exported(t, l, DeckExportPPTX, "B.dc.html")
	if j.State != DeckJobDone || j.Note != "" {
		t.Fatalf("export: %+v", j)
	}
	slide, rels, parts := slidesOf(t, raw, "1")
	if _, ok := parts["ppt/slides/slide2.xml"]; ok || !slices.Contains(linesOf(slide), "Северный створ|1 250 м") {
		t.Errorf("wrong board or line breaks: %q", linesOf(slide))
	}
	if !strings.Contains(slide, `<p:push dir="u"/>`) || !strings.Contains(rels, "https://example.com/harbour") {
		t.Error("missing the board's transition or link")
	}
	if strings.Contains(rels, "127.0.0.1") || strings.Contains(rels, "unused.") || strings.Count(slide, `repeatCount="indefinite"`) != 2 {
		t.Error("expected two locally embedded loops, with no reference to the preview server or rejected source")
	}
	source, err := os.ReadFile(clip)
	if err != nil || !bytes.Equal(parts["ppt/media/video_1_3.mp4"], source) {
		t.Error("the selected local recording was not embedded unchanged")
	}
	effects := effectsOf(t, slide)
	if len(effects) == 0 || effects[len(effects)-1].click != 2 {
		t.Fatalf("want exactly two clicks, got %+v", effects)
	}
	for name, click := range map[string]int{"Глубина": 1, "Buoy": 2, "Link 1": 2, "harbour.mp4": 2, "East 2.mp4": 2} {
		if !slices.ContainsFunc(effects, func(e effectOn) bool {
			return e.target == name && e.click == click && e.class == "entr"
		}) {
			t.Errorf("%s missing from click %d: %+v", name, click, effects)
		}
	}
	// The video has no extra playback delay. Its start must match the
	// entrance of its shape, including any stagger on the outer section.
	enter := slices.IndexFunc(effects, func(e effectOn) bool { return e.target == "harbour.mp4" && e.class == "entr" && e.click == 2 })
	if enter < 0 || effects[enter].delay < 0 {
		t.Fatal("missing video entrance")
	}
	for name, delay := range map[string]int{"West 1.mp4": 90, "East 2.mp4": 170, "harbour.mp4": effects[enter].delay} {
		if !slices.ContainsFunc(effects, func(e effectOn) bool {
			return e.target == name && e.cmd == "playFrom(0.0)" && e.delay == delay && ((name == "West 1.mp4" && e.click == 0) || (name != "West 1.mp4" && e.click == 2))
		}) {
			t.Errorf("wrong playback timing for %s: %+v", name, effects)
		}
	}
}

func TestPPTXMediaRetainsItsOwnShapeAndDelay(t *testing.T) {
	slide := pptxSlide{
		Picture: tinyPNG, Notes: "Показать фарватер",
		Images: []pptxImage{{Name: "absent image"}, {Name: "Marker", Data: tinyPNG, Ext: "png", W: 20, H: 20, Step: 1}},
		Videos: []pptxVideo{{Name: "absent clip"}, {
			Name: "Survey", Media: []byte("fixture"), Ext: "mp4", Poster: tinyPNG, W: 80, H: 40,
			Autoplay: true, Step: 2, DelayMs: 120, Enter: &pptxEffect{DelayMs: 410, DurMs: 320, FadeMs: 320},
		}},
		Texts: []pptxText{{W: 40, H: 20, Runs: []pptxRun{{Text: "Скрыто", Color: "123456", Size: 16, Alpha: 0}}}},
	}
	var buf bytes.Buffer
	if err := writePPTX(&buf, pptxDeck{W: 1280, H: 720, Slides: []pptxSlide{slide}}); err != nil {
		t.Fatal(err)
	}
	xml, rels, parts := slidesOf(t, buf.Bytes(), "1")
	if strings.Contains(xml, "absent") || !strings.Contains(xml, `name="Marker"`) ||
		!strings.Contains(rels, "anim_1_2.png") || !strings.Contains(rels, "video_1_2.mp4") ||
		!strings.Contains(string(parts["ppt/notesSlides/notesSlide1.xml"]), slide.Notes) {
		t.Error("a missing asset displaced a later shape or the notes were lost")
	}
	if !strings.Contains(xml, `<a:alpha val="0"/>`) {
		t.Error("transparent words became visible early")
	}
	effects := effectsOf(t, xml)
	if !slices.ContainsFunc(effects, func(e effectOn) bool {
		return e.target == "Survey" && e.click == 2 && e.cmd == "playFrom(0.0)" && e.delay == 410
	}) {
		t.Errorf("playback starts before the video appears: %+v", effects)
	}
}
