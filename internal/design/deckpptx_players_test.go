package design

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	stdimage "image"
	"image/png"
	"io"
	"regexp"
	"strings"
	"testing"
)

// The two harbour lights are automatic, the operator's inspection camera is manual.
// The second slide reuses the camera for another purpose. Timing and media ids are slide-local.
func TestHarbourPlayersHaveIndependentClocks(t *testing.T) {
	var poster bytes.Buffer
	if err := png.Encode(&poster, stdimage.NewRGBA(stdimage.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	clip := func(name string, step, delay int, auto bool) pptxVideo {
		return pptxVideo{Name: name, Step: step, DelayMs: delay, W: 320, H: 180, X: float64(step * 330),
			Autoplay: auto, Loop: step == 0, Muted: step == 0, Ext: "mp4", Poster: poster.Bytes(), Media: []byte(name)}
	}
	west := clip("West", 0, 90, true)
	east := clip("East", 2, 170, true)
	east.Enter = &pptxEffect{DelayMs: 360, DurMs: 180, FadeMs: 180}
	camera := clip("Camera", 1, 0, false)
	d := pptxDeck{W: 1280, H: 720, Slides: []pptxSlide{
		{Picture: poster.Bytes(), Title: "Огни", Transition: "lift", Videos: []pptxVideo{west, camera, east}},
		{Picture: poster.Bytes(), Title: "Створ", Transition: "none", Videos: []pptxVideo{clip("Camera", 0, 0, true)}},
	}}
	var out bytes.Buffer
	if err := writePPTX(&out, d); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	part := func(name string) string {
		t.Helper()
		f, err := z.Open("ppt/" + name)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			var v struct{}
			if err := xml.Unmarshal(b, &v); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		return string(b)
	}
	for name, want := range map[string]string{"1_1": "West", "1_2": "Camera", "1_3": "East", "2_1": "Camera"} {
		if got := part("media/video_" + name + ".mp4"); got != want {
			t.Errorf("%s carries %q", name, got)
		}
	}
	first, second := part("slides/slide1.xml"), part("slides/slide2.xml")
	calls := regexp.MustCompile(`presetClass="mediacall"[^>]*><p:stCondLst><p:cond delay="([0-9]+)"/>.*?<p:cmd type="call" cmd="playFrom\(0.0\)">.*?<p:spTgt spid="([0-9]+)"`)
	check := func(slide string, expected []string, clicks, videos int) {
		t.Helper()
		got := calls.FindAllStringSubmatch(slide, -1)
		if len(got) != len(expected) || strings.Count(slide, `nodeType="clickEffect"`) != clicks || strings.Count(slide, "<p:video>") != videos {
			t.Fatalf("unexpected start commands, click groups or media nodes: %d / %d / %d", len(got), strings.Count(slide, `nodeType="clickEffect"`), strings.Count(slide, "<p:video>"))
		}
		for i, m := range got {
			if m[2]+"@"+m[1] != expected[i] {
				t.Errorf("video %s starts at %s, expected %s", m[2], m[1], expected[i])
			}
		}
	}
	check(first, []string{"3@90", "5@360"}, 2, 3)
	check(second, []string{"3@0"}, 0, 1)
	if strings.Count(first, `repeatCount="indefinite"`) != 1 || strings.Count(first, `mute="1"`) != 1 ||
		!strings.Contains(first, `<p:push dir="u"/>`) || strings.Contains(second, "<p:transition") ||
		!strings.Contains(first, `evt="onPrev"`) || !strings.Contains(first, `evt="onNext"`) {
		t.Error("the two slides should have independent transitions and playback settings")
	}
	if strings.Contains(part("slides/_rels/slide1.xml.rels"), "External") {
		t.Error("a video depends on an external file")
	}
}
