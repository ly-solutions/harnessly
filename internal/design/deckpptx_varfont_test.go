package design

import (
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tdewolff/font"
)

func webFont(t *testing.T, name string) *font.SFNT {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("vendor", "motion", "fonts", name))
	if err != nil {
		t.Fatal(err)
	}
	if raw, err = font.ToSFNT(raw); err != nil {
		t.Fatal(err)
	}
	sf, err := font.ParseSFNT(raw, 0)
	if err != nil {
		t.Fatal(err)
	}
	return sf
}

func TestFontOfWeightHasThatWeight(t *testing.T) {
	widths := map[int]uint16{}
	for _, w := range []int{100, 400, 700, 900} {
		sf, err := fontOfWeight(webFont(t, "inter-cyrillic-wght-normal.woff2"), w)
		if err != nil {
			t.Fatal(err)
		}
		if len(sf.Tables["fvar"])+len(sf.Tables["gvar"])+len(sf.Tables["HVAR"]) > 0 {
			t.Errorf("%d: the font still has its axes", w)
		}
		widths[w] = sf.GlyphAdvance(sf.GlyphIndex('Ж'))
	}
	was := webFont(t, "inter-cyrillic-wght-normal.woff2")
	if usual := was.GlyphAdvance(was.GlyphIndex('Ж')); widths[400] != usual {
		t.Errorf("the weight the font has by itself moved: %d, was %d", widths[400], usual)
	}
	if !(widths[100] < widths[400] && widths[400] < widths[700] && widths[700] < widths[900]) {
		t.Errorf("widths of Ж: %v", widths)
	}
}

func TestFontOfAllItsAlphabets(t *testing.T) {
	latin := webFont(t, "inter-latin-wght-normal.woff2")
	// Some fonts say how their letters stand in a column: that is written for the one file and stopped the joining.
	n := int(latin.NumGlyphs())
	latin.Tables["vhea"] = make([]byte, 36)
	binary.BigEndian.PutUint32(latin.Tables["vhea"], 0x00010000)
	binary.BigEndian.PutUint16(latin.Tables["vhea"][34:], uint16(n))
	latin.Tables["vmtx"] = make([]byte, 4*n)

	whole, err := fontOfWeight(webFont(t, "inter-cyrillic-wght-normal.woff2"), 700)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := fontOfWeight(latin, 700)
	if err != nil {
		t.Fatal(err)
	}
	if err := mergeSFNTDisjoint(whole, extra); err != nil {
		t.Fatal(err)
	}
	nameFont(whole, "Acme Sans", "Bold", 700, false)
	sf, err := font.ParseSFNT(whole.Write(), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range "Жяё№Az0%«»" {
		if sf.GlyphIndex(r) == 0 {
			t.Errorf("no %c in the font", r)
		}
	}
	if a, b := sf.GlyphAdvance(sf.GlyphIndex('0')), extra.GlyphAdvance(extra.GlyphIndex('0')); a != b {
		t.Errorf("0 is %d wide, was %d", a, b)
	}
	// The checks a strict reader makes: a place for every glyph and one for the end, no names of glyphs that are not
	// there, the old table of letters for Windows beside the full one.
	total := int(sf.NumGlyphs())
	if len(sf.Tables["loca"]) != 4*(total+1) {
		t.Errorf("%d bytes of places for %d glyphs", len(sf.Tables["loca"]), total)
	}
	if len(sf.Tables["hmtx"]) != 4*total {
		t.Errorf("%d bytes of widths for %d glyphs", len(sf.Tables["hmtx"]), total)
	}
	if v := binary.BigEndian.Uint32(sf.Tables["post"]); v != 0x00030000 {
		t.Errorf("post is %x", v)
	}
	if cmap := sf.Tables["cmap"]; binary.BigEndian.Uint16(cmap[6:]) != 1 || binary.BigEndian.Uint16(cmap[20:]) != 4 || binary.BigEndian.Uint16(cmap[14:]) != 10 {
		t.Errorf("cmap begins with %x", cmap[:24])
	}
	os2 := sf.Tables["OS/2"]
	if w, sel := binary.BigEndian.Uint16(os2[4:]), binary.BigEndian.Uint16(os2[62:]); w != 700 || sel&(1<<5) == 0 {
		t.Errorf("OS/2 weight %d, selection %x", w, sel)
	}
	if names := sf.Name.Get(font.NameFontFamily); len(names) == 0 || names[0].String() != "Acme Sans" {
		t.Errorf("family %v", names)
	}
}

func TestPPTXFontsAreOfTheWeightsShown(t *testing.T) {
	l := testDeckLibrary(t)
	for _, f := range []string{"inter-latin-wght-normal.woff2", "inter-cyrillic-wght-normal.woff2"} {
		raw, err := os.ReadFile(filepath.Join("vendor", "motion", "fonts", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.ProjectDir("demo"), f), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	broken := filepath.Join(l.ProjectDir("demo"), "broken.woff2")
	if err := os.WriteFile(broken, []byte("not a font"), 0o644); err != nil {
		t.Fatal(err)
	}
	used := pptxFontUse{}
	used.add(pptxRun{Text: "Заголовок слайда", Font: "Acme", Bold: true, Weight: 680})
	used.add(pptxRun{Text: "Ещё", Font: "Acme", Bold: true, Weight: 800})
	used.add(pptxRun{Text: "Текст", Font: "Acme", Weight: 470})
	if r, b := used.weight("Acme", false), used.weight("Acme", true); r != 470 || b != 680 {
		t.Errorf("weights %d and %d", r, b)
	}
	faces := []deckFontFaceDOM{
		{Family: "Acme", Weight: "100 900", Src: "inter-latin-wght-normal.woff2"},
		{Family: "acme", Weight: "100 900", Src: "inter-cyrillic-wght-normal.woff2"},
	}
	fonts, lacks := buildPPTXFonts(l, "demo", faces, used)
	if len(fonts) != 1 || len(lacks) != 0 {
		t.Fatalf("%d fonts, not whole: %v", len(fonts), lacks)
	}
	width := func(eot []byte) uint16 {
		raw, err := font.ParseEOT(eot)
		if err != nil {
			t.Fatal(err)
		}
		sf, err := font.ParseSFNT(raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		return sf.GlyphAdvance(sf.GlyphIndex('ш'))
	}
	if r, b := width(fonts[0].Regular), width(fonts[0].Bold); r >= b {
		t.Errorf("ш is %d wide in the regular and %d in the bold", r, b)
	}
	if _, lacks := buildPPTXFonts(l, "demo", append(faces, deckFontFaceDOM{Family: "Acme", Weight: "100 900", Src: "broken.woff2"}), used); len(lacks) != 1 {
		t.Errorf("a file that is no font is not told of: %v", lacks)
	}
}

func TestPPTXCarriesFontsOfTheOpenLibrary(t *testing.T) {
	asked := map[string]int{}
	var mu sync.Mutex
	var base string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked[r.URL.Path]++
		mu.Unlock()
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cache-Control", "max-age=600")
		face := func(file, ranges string) string {
			return `@font-face{font-family:'Acme Sans';font-weight:400;src:url(` + base + file + `) format('woff2');unicode-range:` + ranges + `}` +
				`@font-face{font-family:'Acme Sans';font-weight:700;src:url(` + base + file + `) format('woff2');unicode-range:` + ranges + `}`
		}
		switch r.URL.Path {
		case "/css2":
			w.Header().Set("Content-Type", "text/css")
			_, _ = io.WriteString(w, face("/greek.woff2", "U+0370-03FF")+face("/inter-cyrillic-wght-normal.woff2", "U+0301,U+0400-045F")+
				face("/inter-latin-wght-normal.woff2", "U+0000-00FF,U+2000-206F"))
		case "/greek.woff2":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", "font/woff2")
			http.ServeFile(w, r, filepath.Join("vendor", "motion", "fonts", filepath.Base(r.URL.Path)))
		}
	}))
	defer srv.Close()
	base = srv.URL
	prev := deckOpenFonts
	deckOpenFonts = []string{srv.URL + "/"}
	defer func() { deckOpenFonts = prev }()
	l := readyLibrary(t, map[string]string{"A.dc.html": `<!doctype html><html><head><meta charset="utf-8"><link rel="stylesheet" href="` + srv.URL + `/css2?family=Acme+Sans">
<style>html,body{margin:0;background:#fff;font:36px/50px 'Acme Sans'}</style></head><body><h1>Выручка 48 %</h1><p>за год</p></body></html>`}, nil)
	j, raw := exported(t, l, DeckExportPPTX, "")
	if j.Note != "" {
		t.Errorf("note %q", j.Note)
	}
	_, _, parts := slidesOf(t, raw, "1")
	pres := string(parts["ppt/presentation.xml"])
	if !strings.Contains(pres, `typeface="Acme Sans"`) || !strings.Contains(pres, "<p:regular ") || !strings.Contains(pres, "<p:bold ") {
		t.Errorf("the font is not in the file: %s", pres)
	}
	mu.Lock()
	defer mu.Unlock()
	if asked["/greek.woff2"] != 0 {
		t.Error("a part of the font with no letter of the slide was asked for")
	}
}
