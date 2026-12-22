package design

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// newSlides is a new deck in a library of its own, with the runtime's server up.
func newSlides(t *testing.T) (*Library, string) {
	t.Helper()
	l := New(Config{LibraryDir: t.TempDir(), DataDir: t.TempDir(), Offline: true, Texts: Texts{Tag: "test-design", CLI: "acme", AppName: "acme"}})
	t.Cleanup(func() { l.StopServer(); l.StopWatching() })
	p, err := l.CreateProject("Pitch")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.InitSlides(p.ID, DeckInit{Minutes: 10, Tone: DeckToneTalk}); err != nil {
		t.Fatal(err)
	}
	return l, p.ID
}

func TestANewDeckStartsWithASlide(t *testing.T) {
	l, id := newSlides(t)
	dir := l.ProjectDir(id)
	css := readFileT(t, filepath.Join(dir, "deck-theme.css"))
	urls := regexp.MustCompile(`url\("\./([^"]+)"\)`).FindAllStringSubmatch(css, -1)
	if len(urls) != 3 || !strings.Contains(css, `font-family:"Inter"`) {
		t.Fatalf("the font does not come with the deck: %s", css)
	}
	for _, u := range urls {
		if st, err := os.Stat(filepath.Join(dir, u[1])); err != nil || st.Size() < 500 {
			t.Errorf("%s: %v", u[1], err)
		}
	}
	for _, v := range []string{"--deck-ink-mute:#", "--deck-ink-acc:#", "--deck-acc-line:#"} {
		if !strings.Contains(css, v) {
			t.Errorf("no %s in %s", v, css)
		}
	}
	board := readFileT(t, filepath.Join(dir, "_board-template.html"))
	if !strings.Contains(board, "deck-theme.css") || !strings.Contains(board, "deck-base.css") || !BlankBoardHTML(board) {
		t.Errorf("template: %s", board)
	}
	page, err := l.CreatePage(id, PageSpec{Title: "One"})
	if err != nil || page.W == nil || *page.W != 1920 || *page.H != 1080 {
		t.Fatalf("a slide has no size: %+v %v", page, err)
	}

	// What the person or the agent tuned stays when the look changes.
	base := filepath.Join(dir, "deck-base.css")
	if err := os.WriteFile(base, []byte(":root{--t-body:40px}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.InitSlides(id, DeckInit{Minutes: 10, Tone: DeckToneTalk}); err != nil {
		t.Fatal(err)
	}
	if got := readFileT(t, base); got != ":root{--t-body:40px}" {
		t.Errorf("the deck's own sizes were overwritten: %s", got)
	}
}

func TestALibrarysOwnBoardTemplateStays(t *testing.T) {
	l, id := newSlides(t)
	tpl := filepath.Join(l.ProjectDir(id), "_board-template.html")
	if err := os.WriteFile(tpl, []byte("<main class=\"board\">acme</main>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.InitSlides(id, DeckInit{Minutes: 10, Tone: DeckToneTalk}); err != nil {
		t.Fatal(err)
	}
	if got := readFileT(t, tpl); !strings.Contains(got, "acme") {
		t.Errorf("template replaced: %s", got)
	}
}

func TestSlidesAreMadeFromLayouts(t *testing.T) {
	l, id := newSlides(t)
	var names []string
	for _, lay := range DeckLayouts() {
		page, err := l.CreatePage(id, PageSpec{Title: lay.ID, Layout: lay.Address()})
		if err != nil {
			t.Fatalf("%s: %v", lay.ID, err)
		}
		src := readFileT(t, filepath.Join(l.ProjectDir(id), page.File))
		names = append(names, lay.ID+".html")
		if strings.Contains(src, "¦") || strings.Contains(src, `="‹`) || !strings.Contains(src, "‹") {
			t.Errorf("%s: the words of a layout are not in one language: %s", lay.ID, src)
		}
		if !strings.Contains(src, `<section class="slide`) || !strings.Contains(src, "data-block=") || !strings.Contains(src, "deck-base.css") {
			t.Errorf("%s: not a slide: %s", lay.ID, src)
		}
		if regexp.MustCompile(`#[0-9a-fA-F]{3,6}\b`).MatchString(src) || strings.Contains(src, "font-family") {
			t.Errorf("%s: a colour or a font of its own", lay.ID)
		}
	}
	for _, f := range deckStarterFiles() {
		if name, ok := strings.CutPrefix(f, "layouts/"); ok && !slices.Contains(names, name) {
			t.Errorf("%s is in the build and in no list", f)
		}
	}
	if _, err := l.CreatePage(id, PageSpec{Title: "x", Layout: "deck/nope"}); err == nil || !strings.Contains(err.Error(), "deck/nope") {
		t.Errorf("an unknown layout: %v", err)
	}
	site, err := l.CreateProject("Site")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.CreatePage(site.ID, PageSpec{Title: "x", Layout: "deck/cover"}); err == nil {
		t.Error("a slide's layout on a website")
	}
}

// Two rows of flex with paddings of their own drift apart: the names stood beside their parts, and the parts were not the
// shares they said.
func TestThePartsOfAWholeAndTheirNamesShareOneGrid(t *testing.T) {
	src, err := newDeckFS.ReadFile("newdeck/layouts/share.html")
	if err != nil {
		t.Fatal(err)
	}
	grid := regexp.MustCompile(`grid-template-columns: minmax\(0, (\d+)fr\) minmax\(0, (\d+)fr\) minmax\(0, (\d+)fr\)`).FindSubmatch(src)
	if grid == nil || strings.Contains(string(src), "display: flex") {
		t.Fatalf("the shares are not columns of one grid: %s", src)
	}
	for _, share := range grid[1:] {
		if !strings.Contains(string(src), "‹"+string(share)+"¦") {
			t.Errorf("a column of %s fr says another number", share)
		}
	}
}

func TestTheFirstSlideTakesTheEmptyOnesPlace(t *testing.T) {
	l, id := newSlides(t)
	if _, err := l.CreatePage(id, PageSpec{Title: "Talk"}); err != nil {
		t.Fatal(err)
	}
	for i, layout := range []string{"deck/cover-type", "deck/number"} {
		if _, err := l.CreateSlide(id, PageSpec{Title: layout, Layout: layout}); err != nil {
			t.Fatal(err)
		}
		m, err := l.requireModel(id)
		if err != nil || len(m.Pages) != i+1 || m.Pages[0].Title != "deck/cover-type" {
			t.Fatalf("after %s: %+v %v", layout, m.Pages, err)
		}
	}
}

func TestDeckPaletteReads(t *testing.T) {
	for _, c := range [][3]string{{"#ffffff", "#111111", "#ffdd2d"}, {"#f4efe6", "#1d1a16", "#d4502a"}, {"#0f1a2b", "#f2f5fa", "#3a5fd0"}, {"#fff", "#222", "#8fd3c1"}, {"#101010", "#fafafa", "#e01f3d"}} {
		vars, err := DeckPalette(c[0], c[1], c[2])
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		if err := validateDeckVars(vars); err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		for k, v := range deckInkVars(vars) {
			vars[k] = v
		}
		// letters on their ground, and how much contrast they need
		for _, p := range []struct {
			ink, ground string
			least       float64
		}{{"ink", "bg", 7}, {"mute", "bg", 4.5}, {"mute", "panel", 4.5}, {"on-acc", "acc", 3}, {"acc-ink", "bg", 4.5}, {"acc-big", "bg", 3}, {"bg", "ink", 7}, {"ink-mute", "ink", 4.5}, {"ink-acc", "ink", 4.5}} {
			a, _ := parseDeckHex(vars["--deck-"+p.ink])
			b, _ := parseDeckHex(vars["--deck-"+p.ground])
			if got := deckContrast(a, b); got < p.least {
				t.Errorf("%v: %s on %s is %.1f, need %.1f", c, p.ink, p.ground, got, p.least)
			}
		}
	}
	if vars, _ := DeckPalette("#f4f6f3", "#17392d", "#ff7a45"); vars["--deck-acc-ink"] != "#ad532f" {
		t.Errorf("an orange on a green ink stays orange: %s", vars["--deck-acc-ink"])
	}
	for _, bad := range [][3]string{{"#ffffff", "#999999", "#ff0000"}, {"red", "#111111", "#ff0000"}, {"#ffffff", "#111111", "#fefefe"}, {"#ffffff", "#111111", ""}} {
		if _, err := DeckPalette(bad[0], bad[1], bad[2]); err == nil {
			t.Errorf("%v is a palette", bad)
		}
	}
}

func TestSetDeckLookKeepsThePersonsChoice(t *testing.T) {
	l, id := newSlides(t)
	s, err := l.SetDeckLook(id, DeckLook{Bg: "#f4efe6", Ink: "#1d1a16", Accent: "#d4502a", Font: "golos"})
	if err != nil || s.Theme != "own" || s.Font != "golos" || s.Picked {
		t.Fatalf("%+v %v", s, err)
	}
	css := readFileT(t, filepath.Join(l.ProjectDir(id), "deck-theme.css"))
	if !strings.Contains(css, "--deck-acc:#d4502a;") || !strings.Contains(css, `font-family:"Golos Text"`) {
		t.Errorf("css: %s", css)
	}
	// The agent may think again; the built-in themes are still offered.
	if s, err = l.SetDeckLook(id, DeckLook{Bg: "#ffffff", Ink: "#111111", Accent: "#0a7d5a"}); err != nil || len(s.Themes) != 4 {
		t.Fatalf("%+v %v", s, err)
	}
	s.Theme, s.Picked = "vi", true
	if err := l.WriteDeckSettings(id, s); err != nil {
		t.Fatal(err)
	}
	if _, err := l.SetDeckLook(id, DeckLook{Theme: "gr"}); err == nil {
		t.Error("the person's theme was changed unasked")
	}
	if s, err = l.SetDeckLook(id, DeckLook{Theme: "gr", Force: true}); err != nil || s.Theme != "gr" {
		t.Errorf("%+v %v", s, err)
	}
}

func TestAVideoGetsNoSlideFiles(t *testing.T) {
	l := New(Config{LibraryDir: t.TempDir(), DataDir: t.TempDir(), Offline: true, Texts: Texts{Tag: "test-design", CLI: "acme"}})
	t.Cleanup(func() { l.StopServer(); l.StopWatching() })
	p, err := l.CreateProject("Clip")
	if err != nil {
		t.Fatal(err)
	}
	if err := l.InitDeck(p.ID, DeckInit{Minutes: 1, Tone: DeckToneTalk}); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"fonts", "deck-base.css"} {
		if exists(filepath.Join(l.ProjectDir(p.ID), f)) {
			t.Errorf("%s in a project that is not slides", f)
		}
	}
}

// The check draws a slide at its size, reads what is wrong on it and in the deck, and puts all slides on one sheet.
func TestCheckReadsSlides(t *testing.T) {
	if testing.Short() {
		t.Skip("drives a browser")
	}
	l, id := newSlides(t)
	if l.findChrome() == "" {
		t.Skip("no browser on this machine")
	}
	slide := func(body string) string {
		return strings.Replace(string(newDeckFile("board.html")), `<main class="board">`, `<main class="board"><section class="slide" style="position:relative">`+body+`</section>`, 1)
	}
	at := func(tag, x, y, more, text string) string {
		return `<` + tag + ` data-block="Text" style="position:absolute;margin:0;left:` + x + `px;top:` + y + `px;` + more + `">` + text + `</` + tag + `>`
	}
	card := func(x string) string {
		return at("div", x, "400", "width:400px;height:300px;background:var(--deck-panel);padding:30px", "One of three")
	}
	good := at("h2", "120", "96", "width:1200px", "Regulars leave after the third visit") + at("p", "120", "700", "width:800px", "Half of them never hear from us")
	boards := map[string]string{
		"Good":     good,
		"Off":      at("h2", "120", "96", "", "A title") + at("p", "1700", "500", "white-space:nowrap", "A line that runs far off the edge of the slide"),
		"Small":    at("h2", "120", "96", "", "A title") + at("p", "120", "500", "font-size:15px", "Nobody in the room reads this"),
		"Pale":     at("h2", "120", "96", "", "A title") + at("p", "120", "500", "color:#c8c8c8", "Grey words on a white slide"),
		"Overlap":  at("h2", "120", "96", "width:900px", "A long title that goes on two lines here") + at("p", "120", "190", "", "And the text under it"),
		"Steps":    at("h2", "120", "96", "", "A title") + at("p", "120", "500", `width:300px" data-step="1`, "The first of two points here") + at("p", "120", "560", `width:300px" data-step="2`, "The second point"),
		"Spill":    at("h2", "120", "96", "", "A title") + at("div", "120", "400", "width:300px;height:100px;background:var(--deck-panel)", "More words than this box has room for, so they run out below it"),
		"Caption":  at("h2", "120", "96", "", "A title") + `<svg viewBox="0 0 800 600" style="position:absolute;left:900px;top:300px;width:800px;height:600px;font-size:36px"><rect x="100" y="100" width="300" height="300" fill="none" stroke="#111" stroke-width="6"></rect><text x="120" y="412">window</text><text x="140" y="250">inside</text><text x="500" y="250">990</text><path d="M498 238 H565" stroke="#111" stroke-width="4"></path></svg>`,
		"Number":   at("h2", "120", "96", "", "A title") + at("p", "120", "400", "width:300px;font-size:52px", "Visits this year: 32 420 in all") + at("p", "1000", "400", "width:300px;font-size:52px", "Visits this year: 32&nbsp;420 in all"),
		"Dot":      at("h2", "120", "96", "", "A title") + `<svg viewBox="0 0 400 400" style="position:absolute;left:900px;top:400px;width:400px;height:400px"><path d="M200 200h.1" style="fill:none;stroke:var(--deck-ink);stroke-width:120;stroke-linecap:round"></path><text x="180" y="215" style="font-size:44px;fill:var(--deck-bg)">28</text></svg>`,
		"Covered":  at("h2", "120", "96", "", "A title under a picture") + `<img alt="" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='9' height='9'%3E%3Crect width='9' height='9'/%3E%3C/svg%3E" style="position:absolute;left:500px;top:0;width:900px;height:600px">`,
		"Sample":   at("h2", "120", "96", "", "‹The claim›") + `<div data-image-slot style="position:absolute;left:900px;top:300px;width:600px;height:600px"></div>`,
		"Cards 1":  at("p", "120", "60", "letter-spacing:.1em;text-transform:uppercase", "Problem") + at("h2", "120", "120", "", "Three things") + card("120") + card("560") + card("1000"),
		"Cards 2":  at("p", "120", "60", "letter-spacing:.1em;text-transform:uppercase", "Market") + at("h2", "120", "120", "", "Three more") + card("120") + card("560") + card("1000"),
		"Cards 3":  at("p", "120", "60", "letter-spacing:.1em;text-transform:uppercase", "Team") + at("h2", "120", "120", "", "And three") + card("120") + card("560") + card("1000"),
		"Cards 4":  at("p", "120", "60", "letter-spacing:.1em;text-transform:uppercase", "Plan") + at("h2", "120", "120", "", "The last") + card("120") + card("560") + card("1000"),
		"Mock app": good + `<div data-mock style="position:absolute;left:1000px;top:400px;font-size:13px">A small button of the product</div>`,
	}
	names := make([]string, 0, len(boards))
	for name := range boards {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		if _, err := l.CreatePage(id, PageSpec{Title: name, Seed: []byte(slide(boards[name]))}); err != nil {
			t.Fatal(err)
		}
	}
	started := l.StartCheck(id, nil)
	if started == nil || started.Total != len(boards) {
		t.Fatalf("one picture a slide, no phone: %+v", started)
	}
	var r *CheckReport
	for end := time.Now().Add(2 * time.Minute); ; time.Sleep(200 * time.Millisecond) {
		if _, r = l.ReadCheckReport(id); r != nil && r.FinishedAt != nil {
			break
		}
		if time.Now().After(end) {
			t.Fatal("check did not finish")
		}
	}
	if r.Failure != nil {
		t.Fatal(*r.Failure)
	}
	want := map[string][]string{"Good": {}, "Mock app": {}, "Off": {"off-slide"}, "Small": {"small-text"}, "Pale": {"contrast"}, "Overlap": {"overlap"},
		"Steps": {"overlap"}, "Spill": {"spill"}, "Dot": {}, "Caption": {"touch"}, "Number": {"broken-number"},
		"Covered": {"covered"}, "Sample": {"placeholder", "empty-picture"}}
	for _, b := range r.Boards {
		if len(b.Shots) != 1 || b.Shots[0].View != "slide" || b.Shots[0].Screenshot == nil {
			t.Errorf("%s: shots %+v", b.Title, b.Shots)
		}
		if b.Title == "Caption" && len(b.Findings) != 1 {
			t.Errorf("only the caption on the line, not the text in the box nor the struck price: %+v", b.Findings)
		}
		rules, listed := want[b.Title]
		if !listed {
			continue
		}
		got := []string{}
		for _, f := range b.Findings {
			if !slices.Contains(got, f.Rule) && f.Rule != "edge" {
				got = append(got, f.Rule)
			}
			if f.Message == "" || strings.Contains(f.Message, "%") && f.Rule != "covered" {
				t.Errorf("%s: %q", b.Title, f.Message)
			}
		}
		slices.Sort(got)
		slices.Sort(rules)
		if !slices.Equal(got, rules) {
			t.Errorf("%s: %v, want %v (%+v)", b.Title, got, rules, b.Findings)
		}
		if (b.Status == statusOK) != (len(rules) == 0) {
			t.Errorf("%s: status %s", b.Title, b.Status)
		}
	}
	agent := l.ForAgent(r)
	if agent.Sheet == nil || agent.SlideErrors() < 6 {
		t.Fatalf("for the agent: %+v", agent)
	}
	if st, err := os.Stat(*agent.Sheet); err != nil || st.Size() < 5000 {
		t.Errorf("sheet: %v", err)
	}
}
