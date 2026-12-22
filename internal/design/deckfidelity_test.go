package design

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	img "image"
	"image/color"
	"image/draw"
	"image/png"
	"io"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// The bench of the exports: it exports real projects through the package's own jobs and compares every page with a
// picture of its board. It is not part of the suite: it needs projects, a browser and a program that draws a PDF.
//
//	DECK_FIDELITY_LIB=<a copy of a library> DECK_FIDELITY_OUT=<folder> DECK_FIDELITY_DECKS=a,b DECK_FIDELITY_FORMATS=pdf,png,html,pptx \
//	  go test ./internal/design -run TestDeckFidelity -v -timeout 60m
//
// Never point it at a library in use: an export writes into the project's .media folder.

// fidelityPage is what the bench says of one page of one export.
type fidelityPage struct {
	Deck   string  `json:"deck"`
	Format string  `json:"format"`
	Page   int     `json:"page"`
	Title  string  `json:"title"`
	Mean   float64 `json:"mean"`   // mean difference of a channel, 0..255
	Worst  float64 `json:"worst"`  // the worst 24 px block's mean difference
	Bad    float64 `json:"bad"`    // the share of blocks that differ by more than 24, per cent
	SizeOK bool    `json:"sizeOk"` // the page has the board's proportions
	Note   string  `json:"note,omitempty"`
}

func TestDeckFidelity(t *testing.T) {
	lib, out := os.Getenv("DECK_FIDELITY_LIB"), os.Getenv("DECK_FIDELITY_OUT")
	if lib == "" || out == "" {
		t.Skip("the bench runs on real projects: set DECK_FIDELITY_LIB and DECK_FIDELITY_OUT")
	}
	l := New(Config{LibraryDir: lib, PlatformAPI: "/api/x", Texts: Texts{Tag: "bench-design", CLI: "acme"}})
	defer l.StopWatching()
	defer l.StopServer()
	split := func(v string) []string {
		return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	formats := split(os.Getenv("DECK_FIDELITY_FORMATS"))
	if len(formats) == 0 {
		formats = []string{"pdf", "png", "html"}
	}
	var pages []fidelityPage
	for _, deck := range split(os.Getenv("DECK_FIDELITY_DECKS")) {
		dir := filepath.Join(out, deck)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		slides, refs := fidelityRefs(t, l, deck, dir)
		for _, f := range formats {
			began := time.Now()
			job, err := l.StartDeckExport(deck, DeckExportFormat(f), "", false)
			if err != nil {
				t.Fatal(err)
			}
			for job.State == DeckJobQueued || job.State == DeckJobRunning {
				time.Sleep(50 * time.Millisecond)
				job, _, _ = l.DeckExportJobOf(deck, job.ID)
			}
			took := time.Since(began)
			if job.State != DeckJobDone {
				t.Logf("%-46s %-5s FAILED in %.1fs: %s", deck, f, took.Seconds(), *job.Error)
				continue
			}
			d, _ := l.DeckExportDownload(deck, job.ID)
			raw, err := os.ReadFile(d.Path)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, "export-"+f+filepath.Ext(d.Name))
			if err := os.WriteFile(file, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			var got []img.Image
			note := ""
			switch f {
			case "pdf":
				got, note = fidelityPDF(t, file, dir)
			case "png":
				got = fidelityZip(t, raw)
			case "html":
				got = fidelityHTML(t, l, file, slides)
			}
			t.Logf("%-46s %-5s %5.1fs %7.2f MB pages %d of %d %s %s", deck, f, took.Seconds(), float64(len(raw))/1e6, len(got), len(slides), note, job.Note)
			found := make([]fidelityPage, min(len(slides), len(got)))
			var wg sync.WaitGroup
			for i := range found {
				wg.Go(func() {
					p := fidelityCompare(refs[i], got[i])
					p.Deck, p.Format, p.Page, p.Title = deck, f, i+1, slides[i].Title
					found[i] = p
					fidelitySheet(t, filepath.Join(dir, fmt.Sprintf("%s-%02d.png", f, i+1)), refs[i], got[i])
				})
			}
			wg.Wait()
			pages = append(pages, found...)
		}
	}
	sort.SliceStable(pages, func(i, j int) bool { return pages[i].Bad > pages[j].Bad })
	for _, p := range pages {
		if p.Bad > 0.5 || !p.SizeOK {
			t.Logf("%-5s %-30.30s p%-3d mean %5.2f worst %5.1f bad %5.1f%% size %v %s %s", p.Format, p.Deck, p.Page, p.Mean, p.Worst, p.Bad, p.SizeOK, p.Title, p.Note)
		}
	}
	b, _ := json.MarshalIndent(pages, "", " ")
	_ = os.WriteFile(filepath.Join(out, "report.json"), b, 0o644)
}

// fidelityRefs are pictures of the boards as a person sees them: opened one by one at their size with motion on, and
// given all the time they need. It shares nothing with the exporters but the browser.
func fidelityRefs(t *testing.T, l *Library, deck, dir string) ([]deckSlideSrc, []img.Image) {
	t.Helper()
	slides, err := l.deckSlides(deck)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := l.newDeckShooter(deck)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.close()
	// How long a board is let to come to rest: long enough not to depend on what the exporters wait for.
	wait, err := time.ParseDuration(os.Getenv("DECK_FIDELITY_WAIT"))
	if err != nil {
		wait = 5 * time.Second
	}
	refs := make([]img.Image, len(slides))
	for i, sl := range slides {
		file := filepath.Join(dir, fmt.Sprintf("ref-%02d.png", i+1))
		if raw, err := os.ReadFile(file); err == nil {
			if im, err := png.Decode(bytes.NewReader(raw)); err == nil {
				refs[i] = im
				continue
			}
		}
		tab, err := sh.tab()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tab.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": sl.W, "height": sl.H, "deviceScaleFactor": 1, "mobile": false}); err != nil {
			t.Fatal(err)
		}
		if err := tab.navigate(sh.url(sl)); err != nil {
			t.Fatal(err)
		}
		_, _ = tab.eval(`(async()=>{document.querySelectorAll('[data-tk-library-bar]').forEach((n)=>n.remove());await document.fonts.ready;` +
			`await Promise.race([Promise.all([...document.images].map((i)=>i.decode().catch(()=>0))),new Promise((ok)=>setTimeout(ok,2000))]);return 1})()`)
		time.Sleep(wait)
		pic, err := tab.png()
		if err != nil {
			t.Fatal(err)
		}
		tab.close()
		_ = os.WriteFile(file, pic, 0o644)
		if refs[i], err = png.Decode(bytes.NewReader(pic)); err != nil {
			t.Fatal(err)
		}
	}
	return slides, refs
}

var fidelityImage = regexp.MustCompile(`/Subtype\s*/Image`)

// fidelityPDF draws the pages of a PDF at 96 dpi, a pixel of the board to a pixel, with the program of
// DECK_FIDELITY_RASTER, run as `<program> file.pdf <folder>`: it writes p001.png, p002.png… and text.txt. PDFium, the
// engine of Chrome's viewer, is the one to use: Ghostscript drops an image under a mask that other viewers show.
func fidelityPDF(t *testing.T, file, dir string) ([]img.Image, string) {
	t.Helper()
	raster := os.Getenv("DECK_FIDELITY_RASTER")
	if raster == "" {
		t.Fatal("set DECK_FIDELITY_RASTER to a program that draws the pages of a PDF")
	}
	tmp := t.TempDir()
	began := time.Now()
	if o, err := exec.Command(raster, file, tmp).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v %s", raster, err, o)
	}
	drawn := time.Since(began)
	text, _ := os.ReadFile(filepath.Join(tmp, "text.txt"))
	_ = os.WriteFile(filepath.Join(dir, "export-pdf.txt"), text, 0o644)
	raw, _ := os.ReadFile(file)
	names, _ := filepath.Glob(filepath.Join(tmp, "*.png"))
	sort.Strings(names)
	var out []img.Image
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, im)
	}
	return out, fmt.Sprintf("text %d chars, %d images, %d links, drawn in %.1fs", len([]rune(strings.Join(strings.Fields(string(text)), ""))),
		len(fidelityImage.FindAll(raw, -1)), bytes.Count(raw, []byte("/URI (")), drawn.Seconds())
}

func fidelityZip(t *testing.T, raw []byte) []img.Image {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	var out []img.Image
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		im, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, im)
	}
	return out
}

// fidelityHTML opens the exported file from the disk, as the person will, and goes through its slides.
func fidelityHTML(t *testing.T, l *Library, file string, slides []deckSlideSrc) []img.Image {
	t.Helper()
	br, err := l.launchBrowser(l.findChrome())
	if err != nil {
		t.Fatal(err)
	}
	sh := &deckShooter{l: l, br: br}
	defer sh.close()
	tab, err := sh.tab()
	if err != nil {
		t.Fatal(err)
	}
	var out []img.Image
	for i, sl := range slides {
		if _, err := tab.call("Emulation.setDeviceMetricsOverride", map[string]any{"width": sl.W, "height": sl.H, "deviceScaleFactor": 1, "mobile": false}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err := tab.navigate((&url.URL{Scheme: "file", Path: file}).String()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Second)
		} else if _, err := tab.eval("document.getElementById('x').click();true"); err != nil {
			t.Fatal(err)
		}
		_, _ = tab.eval("document.getElementById('bar').style.display='none';true")
		time.Sleep(700 * time.Millisecond)
		pic, err := tab.png()
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(pic))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, im)
	}
	return out
}

// fidelityScale draws src at w×h, each pixel the mean of what it covers.
func fidelityScale(src img.Image, w, h int) *img.RGBA {
	b := src.Bounds()
	rgba, ok := src.(*img.RGBA)
	if !ok || b.Min != (img.Point{}) {
		rgba = img.NewRGBA(img.Rect(0, 0, b.Dx(), b.Dy()))
		draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	}
	if b.Dx() == w && b.Dy() == h {
		return rgba
	}
	out := img.NewRGBA(img.Rect(0, 0, w, h))
	for y := range h {
		y0, y1 := y*b.Dy()/h, max((y+1)*b.Dy()/h, y*b.Dy()/h+1)
		for x := range w {
			x0, x1 := x*b.Dx()/w, max((x+1)*b.Dx()/w, x*b.Dx()/w+1)
			var sum [3]int
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					o := rgba.PixOffset(sx, sy)
					for c := range 3 {
						sum[c] += int(rgba.Pix[o+c])
					}
				}
			}
			n := (y1 - y0) * (x1 - x0)
			out.SetRGBA(x, y, color.RGBA{uint8(sum[0] / n), uint8(sum[1] / n), uint8(sum[2] / n), 255})
		}
	}
	return out
}

func fidelityCompare(ref, got img.Image) fidelityPage {
	rb, gb := ref.Bounds(), got.Bounds()
	p := fidelityPage{SizeOK: math.Abs(float64(rb.Dx())/float64(rb.Dy())-float64(gb.Dx())/float64(gb.Dy())) < 0.01}
	if !p.SizeOK {
		p.Note = fmt.Sprintf("%dx%d for %dx%d", gb.Dx(), gb.Dy(), rb.Dx(), rb.Dy())
	}
	a, b := fidelityScale(ref, rb.Dx(), rb.Dy()), fidelityScale(got, rb.Dx(), rb.Dy())
	// The means of blocks are compared, not pixels: two engines smooth the edges of letters differently.
	const side = 24
	blocks, bad := 0, 0
	var total float64
	for by := 0; by+side <= rb.Dy(); by += side {
		for bx := 0; bx+side <= rb.Dx(); bx += side {
			var sa, sb [3]float64
			for y := by; y < by+side; y++ {
				for x := bx; x < bx+side; x++ {
					oa, ob := a.PixOffset(x, y), b.PixOffset(x, y)
					for c := range 3 {
						sa[c] += float64(a.Pix[oa+c])
						sb[c] += float64(b.Pix[ob+c])
					}
				}
			}
			d := 0.0
			for c := range 3 {
				d = max(d, math.Abs(sa[c]-sb[c])/(side*side))
			}
			blocks++
			total += d
			p.Worst = max(p.Worst, d)
			if d > 24 {
				bad++
			}
		}
	}
	p.Mean, p.Bad = total/float64(max(blocks, 1)), 100*float64(bad)/float64(max(blocks, 1))
	return p
}

// fidelitySheet is the board and the page side by side, for the eye.
func fidelitySheet(t *testing.T, file string, ref, got img.Image) {
	t.Helper()
	const w = 960
	h := max(1, w*ref.Bounds().Dy()/ref.Bounds().Dx())
	gh := max(1, w*got.Bounds().Dy()/got.Bounds().Dx())
	sheet := img.NewRGBA(img.Rect(0, 0, 2*w+20, max(h, gh)))
	draw.Draw(sheet, sheet.Bounds(), img.NewUniform(color.RGBA{255, 0, 255, 255}), img.Point{}, draw.Src)
	draw.Draw(sheet, img.Rect(0, 0, w, h), fidelityScale(ref, w, h), img.Point{}, draw.Src)
	draw.Draw(sheet, img.Rect(w+20, 0, 2*w+20, gh), fidelityScale(got, w, gh), img.Point{}, draw.Src)
	var b bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, sheet); err != nil {
		t.Error(err)
	}
	if err := os.WriteFile(file, b.Bytes(), 0o644); err != nil {
		t.Error(err)
	}
}
