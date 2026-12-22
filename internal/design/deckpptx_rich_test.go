package design

import (
	"bytes"
	"context"
	"encoding/xml"
	stdimage "image"
	"image/color"
	"image/gif"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tdewolff/font"
)

func makeAnimatedGIF(t *testing.T) []byte {
	t.Helper()
	pal := color.Palette{color.RGBA{0, 0, 0, 255}, color.RGBA{255, 0, 0, 255}}
	f1 := stdimage.NewPaletted(stdimage.Rect(0, 0, 4, 4), pal)
	f2 := stdimage.NewPaletted(stdimage.Rect(0, 0, 4, 4), pal)
	f2.SetColorIndex(1, 1, 1)
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, &gif.GIF{
		Image: []*stdimage.Paletted{f1, f2},
		Delay: []int{10, 10},
	}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPPTXRichFeaturesAndOfficeValidation(t *testing.T) {
	// Decode and merge real vendored latin+cyrillic Inter woff2 fonts into an EOT .fntdata.
	latinPath := filepath.Join("vendor", "motion", "fonts", "inter-latin-wght-normal.woff2")
	cyrPath := filepath.Join("vendor", "motion", "fonts", "inter-cyrillic-wght-normal.woff2")
	latinRaw, err := os.ReadFile(latinPath)
	if err != nil {
		t.Fatalf("read latin font: %v", err)
	}
	cyrRaw, err := os.ReadFile(cyrPath)
	if err != nil {
		t.Fatalf("read cyrillic font: %v", err)
	}
	sf1Raw, err := font.ToSFNT(latinRaw)
	if err != nil {
		t.Fatalf("ToSFNT latin: %v", err)
	}
	sf2Raw, err := font.ToSFNT(cyrRaw)
	if err != nil {
		t.Fatalf("ToSFNT cyrillic: %v", err)
	}
	sf1, err := font.ParseSFNT(sf1Raw, 0)
	if err != nil {
		t.Fatalf("parse latin sfnt: %v", err)
	}
	sf2, err := font.ParseSFNT(sf2Raw, 0)
	if err != nil {
		t.Fatalf("parse cyrillic sfnt: %v", err)
	}
	if err := mergeSFNTDisjoint(sf1, sf2); err != nil {
		t.Fatalf("merge latin+cyrillic: %v", err)
	}
	// Verify both Latin 'A' and Cyrillic 'Ж' are present in the merged font.
	if sf1.GlyphIndex('A') == 0 || sf1.GlyphIndex('Ж') == 0 {
		t.Fatalf("merged font missing glyphs: A=%d Ж=%d", sf1.GlyphIndex('A'), sf1.GlyphIndex('Ж'))
	}
	mergedTTF := sf1.Write()
	eotBytes, err := ttfToEOT(mergedTTF, "Inter", "Regular", 400, false, sf1)
	if err != nil {
		t.Fatalf("ttfToEOT: %v", err)
	}
	// Verify EOT wrapper parses cleanly back to SFNT.
	if roundtrip, err := font.ParseEOT(eotBytes); err != nil || len(roundtrip) != len(mergedTTF) {
		t.Fatalf("ParseEOT roundtrip failed: err=%v len=%d want=%d", err, len(roundtrip), len(mergedTTF))
	}

	animGIF := makeAnimatedGIF(t)
	if !isAnimatedGIF(animGIF) {
		t.Fatal("expected animated GIF to be detected")
	}

	deck := pptxDeck{
		Title: "Rich Export Test",
		W:     1920,
		H:     1080,
		Lang:  "ru-RU",
		Theme: &pptxThemeSpec{
			Name:    "Acme",
			Major:   "Inter",
			Minor:   "Inter",
			DK1:     "#101118",
			LT1:     "#ffffff",
			Accent1: "#7b61ff",
			Accent2: "#6546ed",
		},
		Fonts: []pptxEmbeddedFont{
			{Family: "Inter", PANOSE: panoseHex(sf1), Regular: eotBytes, Bold: eotBytes},
		},
		Slides: []pptxSlide{
			{
				Title:      "Animations & Media",
				Picture:    tinyPNG,
				Transition: "fade",
				Images: []pptxImage{
					{X: 100, Y: 100, W: 200, H: 200, Ext: "gif", Data: animGIF, Name: "Live GIF"},
				},
				Videos: []pptxVideo{
					{
						X: 900, Y: 100, W: 640, H: 360, Ext: "mp4",
						Media: []byte("fake-mp4-bytes"), Poster: tinyPNG, PosterExt: "png",
						Name: "demo.mp4", Autoplay: true, Loop: true, Muted: true,
					},
				},
				Texts: []pptxText{
					{
						X: 100, Y: 400, W: 600, H: 80, Align: "l", LineH: 60,
						Enter: &pptxEffect{DelayMs: 200, DurMs: 500, FadeMs: 300, Moves: []pptxMove{{DY: 0.02, SX: 1, SY: 1}, {At: 1, SX: 1, SY: 1}}},
						Runs:  []pptxRun{{Text: "Заголовок", Size: 48, Bold: true, Color: "101118", Alpha: 1, Font: "Inter"}},
					},
					{
						X: 100, Y: 520, W: 600, H: 60, Align: "l", LineH: 40, Step: 1,
						Runs: []pptxRun{{Text: "Шаг 1", Size: 32, Color: "7b61ff", Alpha: 0.7, Font: "Inter", Href: "https://harnessly.ru"}},
					},
					{
						X: 100, Y: 600, W: 600, H: 60, Align: "l", LineH: 40, Step: 2,
						Enter: &pptxEffect{DurMs: 480, FadeMs: 480, Moves: []pptxMove{{SX: 0.86, SY: 0.86}, {At: 1, SX: 1, SY: 1}}},
						Runs:  []pptxRun{{Text: "Шаг 2", Size: 32, Color: "d4ff3a", Alpha: 1, Font: "Inter"}},
					},
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := writePPTX(&buf, deck); err != nil {
		t.Fatalf("writePPTX: %v", err)
	}
	parts := unzipAll(t, buf.Bytes())

	// Validate every XML and .rels part is well-formed.
	for name, b := range parts {
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := d.Token(); err != nil {
					if err != io.EOF {
						t.Fatalf("%s is not well-formed XML: %v", name, err)
					}
					break
				}
			}
		}
	}

	// Check embedded fonts, theme, GIF, video autoplay/loop/mute, transition, steps, hyperlink.
	pres := string(parts["ppt/presentation.xml"])
	for _, want := range []string{`embedTrueTypeFonts="1"`, `<p:embeddedFontLst>`, `typeface="Inter"`, `<p:regular r:id=`, `<p:bold r:id=`} {
		if !strings.Contains(pres, want) {
			t.Errorf("presentation.xml missing %s", want)
		}
	}
	if len(parts["ppt/fonts/font1.fntdata"]) == 0 {
		t.Error("missing ppt/fonts/font1.fntdata")
	}
	ct := string(parts["[Content_Types].xml"])
	for _, want := range []string{`Extension="gif" ContentType="image/gif"`, `Extension="fntdata" ContentType="application/x-fontdata"`, `Extension="mp4" ContentType="video/mp4"`} {
		if !strings.Contains(ct, want) {
			t.Errorf("[Content_Types].xml missing %s", want)
		}
	}
	theme := string(parts["ppt/theme/theme1.xml"])
	for _, want := range []string{`lastClr="101118"`, `val="7B61FF"`, `typeface="Inter"`} {
		if !strings.Contains(theme, want) {
			t.Errorf("theme1.xml missing %s", want)
		}
	}
	s1 := string(parts["ppt/slides/slide1.xml"])
	for _, want := range []string{
		`p14:dur="380"><p:fade/></p:transition>`,
		`cmd="playFrom(0.0)"`,
		`mute="1"`,
		`repeatCount="indefinite"`,
		`nodeType="clickEffect"`,
		`presetClass="entr"`,
		`<a:hlinkClick r:id="`,
		`<a:ea typeface="Inter"/>`,
	} {
		if !strings.Contains(s1, want) {
			t.Errorf("slide1.xml missing %s", want)
		}
	}
	s1Rels := string(parts["ppt/slides/_rels/slide1.xml.rels"])
	if !strings.Contains(s1Rels, `Target="https://harnessly.ru" TargetMode="External"`) {
		t.Errorf("slide1.xml.rels missing external hyperlink: %s", s1Rels)
	}
	if !strings.Contains(s1Rels, `../media/anim_1_1.gif`) {
		t.Errorf("slide1.xml.rels missing animated gif rel: %s", s1Rels)
	}

	// Verify LibreOffice opens and converts the rich PPTX cleanly.
	if !testing.Short() {
		if soffice, err := exec.LookPath("soffice"); err == nil {
			dir := t.TempDir()
			file := filepath.Join(dir, "rich.pptx")
			if err := os.WriteFile(file, buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("nice", "-n", "15", soffice, "--headless",
				"-env:UserInstallation=file://"+filepath.Join(dir, "profile"),
				"--convert-to", "pdf", "--outdir", dir, file)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("soffice failed on rich PPTX: %v\n%s", err, out)
			}
			pdf, err := os.ReadFile(filepath.Join(dir, "rich.pdf"))
			if err != nil {
				t.Fatal(err)
			}
			if n := deckPDFPages(pdf); n != 1 {
				t.Fatalf("LibreOffice produced %d pages, want 1", n)
			}
		}
	}
}

func TestResolveDeckAssetPaths(t *testing.T) {
	l := testDeckLibrary(t)
	project := l.ProjectDir("demo")
	mediaDir := filepath.Join(project, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(mediaDir, "clip.mp4")
	if err := os.WriteFile(clip, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []string{
		"./media/clip.mp4",
		"media/clip.mp4",
		"http://127.0.0.1:4400/a/demo/p/media/clip.mp4",
		"http://localhost:4400/a/demo/p/media/clip.mp4?v=1",
		"/a/demo/p/media/clip.mp4",
		"/project/media/clip.mp4",
	}
	for _, raw := range cases {
		got := l.resolveDeckAsset("demo", "One.dc.html", raw)
		if got != clip {
			t.Errorf("resolveDeckAsset(%q) = %q, want %q", raw, got, clip)
		}
	}
	// Traversal & remote URLs must be rejected.
	for _, bad := range []string{"../secret.mp4", "https://example.com/a.mp4", "/a/other/p/media/clip.mp4"} {
		if got := l.resolveDeckAsset("demo", "One.dc.html", bad); got != "" {
			t.Errorf("resolveDeckAsset(%q) = %q, want empty", bad, got)
		}
	}
}

func TestPPTXRealDeckExport(t *testing.T) {
	libDir := os.Getenv("HARNESSLY_REAL_DECK_DIR")
	artifact := os.Getenv("HARNESSLY_REAL_DECK_ID")
	if libDir == "" || artifact == "" {
		t.Skip("set HARNESSLY_REAL_DECK_DIR and HARNESSLY_REAL_DECK_ID to test on a real deck")
	}
	l := New(Config{LibraryDir: libDir, PlatformAPI: "/api/x", Texts: Texts{Tag: "test-design", CLI: "acme"}})
	defer l.StopWatching()

	outPath := os.Getenv("HARNESSLY_REAL_DECK_OUT")
	if outPath == "" {
		outPath = filepath.Join(t.TempDir(), artifact+".pptx")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	if err := runDeckPPTX(ctx, DeckExportRun{
		L:        l,
		Artifact: artifact,
		Out:      outPath,
		Progress: func(float64) {},
	}); err != nil {
		t.Fatalf("runDeckPPTX(%s): %v", artifact, err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	parts := unzipAll(t, raw)
	var slides, videos, gifs, fonts int
	for name, b := range parts {
		if strings.HasSuffix(name, ".xml") || strings.HasSuffix(name, ".rels") {
			d := xml.NewDecoder(bytes.NewReader(b))
			for {
				if _, err := d.Token(); err != nil {
					if err != io.EOF {
						t.Fatalf("%s invalid XML: %v", name, err)
					}
					break
				}
			}
		}
		switch {
		case strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml"):
			slides++
		case strings.HasPrefix(name, "ppt/media/video_") && strings.HasSuffix(name, ".mp4"):
			videos++
		case strings.HasPrefix(name, "ppt/media/anim_") && strings.HasSuffix(name, ".gif"):
			gifs++
		case strings.HasPrefix(name, "ppt/fonts/") && strings.HasSuffix(name, ".fntdata"):
			fonts++
		}
	}
	t.Logf("deck=%s size=%dKB slides=%d videos=%d gifs=%d embeddedFonts=%d", artifact, len(raw)/1024, slides, videos, gifs, fonts)
	if slides == 0 {
		t.Fatal("no slides exported")
	}
	if fonts == 0 {
		t.Errorf("expected embedded fonts for %s", artifact)
	}
	// Validate in LibreOffice.
	if soffice, err := exec.LookPath("soffice"); err == nil {
		dir := t.TempDir()
		cmd := exec.CommandContext(ctx, "nice", "-n", "15", soffice, "--headless",
			"-env:UserInstallation=file://"+filepath.Join(dir, "profile"),
			"--convert-to", "pdf", "--outdir", dir, outPath)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("soffice failed: %v\n%s", err, out)
		}
		pdfName := strings.TrimSuffix(filepath.Base(outPath), ".pptx") + ".pdf"
		pdf, err := os.ReadFile(filepath.Join(dir, pdfName))
		if err != nil {
			t.Fatal(err)
		}
		if n := deckPDFPages(pdf); n != slides {
			t.Fatalf("LibreOffice produced %d pages, want %d", n, slides)
		}
		t.Logf("LibreOffice verified %d/%d pages OK", deckPDFPages(pdf), slides)
	}
}
