package design

import (
	_ "embed"
	"encoding/json"
	"fmt"
	picture "image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// The check of a slide deck looks at every slide at the size it is shown at, not as a page on a desktop and a phone,
// and reads what a machine can see on it: text off the slide or under a picture, small type, weak contrast
// (decklint.js). The slides' facts are then compared with each other: one composition over and over, a grid of cards or a
// label above the title on every slide are defects of the deck, not of a slide. The words say what to do about it: the
// reader is the agent that drew the slide.

//go:embed decklint.js
var deckLintJS string

// The levels of a finding: an error fails `design check`, a warning is a thing to look at.
const (
	SlideError   = "error"
	SlideWarning = "warning"
)

// SlideFinding is one defect of a slide or of the deck.
type SlideFinding struct {
	Rule  string `json:"rule"`
	Level string `json:"level"`
	// Block is the data-block the text stands in, Text its start; both empty for a finding of the whole deck.
	Block string `json:"block,omitempty"`
	Text  string `json:"text,omitempty"`
	// Slides are the slides a finding of the deck is about, by title.
	Slides  []string `json:"slides,omitempty"`
	Message string   `json:"message"`
}

// slideFacts is what the slides are compared by.
type slideFacts struct {
	Title         string `json:"title"`
	TitleX        int    `json:"titleX"`
	TitleY        int    `json:"titleY"`
	TitleSize     int    `json:"titleSize"`
	TitleCentered bool   `json:"titleCentered"`
	Words         int    `json:"words"`
	Kicker        string `json:"kicker"`
	Tinted        bool   `json:"tinted"`
	// Cards is the size of the largest set of boxes alike.
	Cards int `json:"cards"`
	Pills int `json:"pills"`
	// Boxed is the share of the slide under its title that boxes cover, in percent.
	Boxed int `json:"boxed"`
	// Cells is the composition: a 12 × 7 grid of T (title), t (text), p (picture), c (box) and . (empty).
	Cells string `json:"cells"`
}

type rawFinding struct {
	Rule  string  `json:"rule"`
	Block string  `json:"block"`
	Text  string  `json:"text"`
	N     float64 `json:"n"`
	Limit float64 `json:"limit"`
}

type slideReading struct {
	Findings []rawFinding `json:"findings"`
	Facts    slideFacts   `json:"facts"`
}

// slideView is the size a deck's slide is checked at: its own, else the size a slide is shown at.
func slideView(b Board) checkView {
	v := checkView{ID: slideViewID, Width: deckSlideDefaultW, Height: deckSlideDefaultH}
	if b.W != nil && b.H != nil && *b.W > 0 && *b.H > 0 {
		v.Width, v.Height = *b.W, *b.H
	}
	return v
}

const slideViewID = "slide"

// IsSlides: the project is a deck of slides and not a video, which keeps the deck's settings file too.
func (l *Library) IsSlides(id string) bool { return l.IsDeck(id) && !l.IsVideo(id) }

// checkViewsOf are the views a board of the project is checked in.
func (l *Library) checkViewsOf(id string, b Board) []checkView {
	if l.IsSlides(id) {
		return []checkView{slideView(b)}
	}
	return checkViews
}

// readSlide runs the reading in the slide open in the tab; nil when the page gives none.
func readSlide(cdp *cdpPipe, session string) *slideReading {
	res, err := cdp.send("Runtime.evaluate", map[string]any{"expression": "JSON.stringify(" + strings.TrimSpace(stripLeadingComments(deckLintJS)) + ")",
		"returnByValue": true}, session)
	if err != nil {
		return nil
	}
	r, _ := res["result"].(map[string]any)
	s, _ := r["value"].(string)
	var out slideReading
	if s == "" || json.Unmarshal([]byte(s), &out) != nil {
		return nil
	}
	return &out
}

func stripLeadingComments(js string) string {
	for strings.HasPrefix(js, "//") {
		_, js, _ = strings.Cut(js, "\n")
	}
	return js
}

type slideRule struct {
	level  string
	en, ru string
}

// slideRules word the findings of one slide; %v are the number read and its limit, in the order the text takes them.
var slideRules = map[string]slideRule{
	"off-slide": {SlideError, "the text runs %[1]v px off the slide: shorten it, or give its block the room", "текст уходит за край слайда на %[1]v px: сократи его или дай блоку место"},
	"cut-off":   {SlideError, "the text is cut off by %[1]v px by its block: shorten it or make the block larger", "текст обрезан своим блоком на %[1]v px: сократи его или увеличь блок"},
	"spill":     {SlideError, "the text sticks %[1]v px out of its box: shorten it or let the box grow with it", "текст вылез из своей плашки на %[1]v px: сократи его или дай плашке расти по тексту"},
	"covered":   {SlideError, "a picture or a box covers %[1]v%% of the text: move one of them", "картинка или плашка закрывает %[1]v%% текста: разведи их"},
	"touch":     {SlideError, "a line of the drawing runs into the text: move the text clear of it, or give it a ground of its own", "линия рисунка заходит на текст: отведи текст от неё или дай ему свой фон"},
	"overlap":   {SlideError, "two texts lie on each other: move or shorten one", "два текста лежат друг на друге: разведи или сократи"},
	"small-text": {SlideError, "%[1]v px on a 1920 px slide cannot be read from a seat, at least %[2]v: cut words until the larger size fits, do not shrink the type",
		"%[1]v px на слайде 1920 px не прочесть с места, нужно от %[2]v: убирай слова, пока крупный кегль не поместится, а не уменьшай его"},
	"broken-number": {SlideError, "the end of a line tears a number apart: put &nbsp; between its parts and before its unit", "конец строки разорвал число: поставь &nbsp; между его частями и перед единицей"},
	"contrast": {SlideError, "contrast %[1]v:1 with what is under it, at least %[2]v:1: take --deck-ink or --deck-mute (on an accent --deck-on-acc)",
		"контраст с фоном %[1]v:1, нужно от %[2]v:1: возьми --deck-ink или --deck-mute (на акценте --deck-on-acc)"},
	"placeholder":   {SlideError, "the layout's sample text is still there: write the slide's own or remove the block", "остался текст-образец макета: напиши свой или убери блок"},
	"emoji":         {SlideError, "an emoji stands in for a picture: remove it or draw the thing", "эмодзи вместо картинки: убери или нарисуй сам предмет"},
	"gradient-text": {SlideError, "gradient-filled letters: use a plain --deck-* colour", "буквы залиты градиентом: возьми сплошной цвет --deck-*"},
	"empty-picture": {SlideWarning, "the place for a picture is empty: put a picture or a drawing in, or take a layout that needs none (leave it only when the person draws it)",
		"место для картинки пустое: вставь картинку или рисунок или возьми макет, которому она не нужна (оставляй, только если рисовать будет человек)"},
	"edge": {SlideWarning, "%[1]v px from the slide's edge: keep the deck's margins", "%[1]v px до края слайда: держи поля презентации"},
	"wordy": {SlideWarning, "%[1]v words on the slide, over %[2]v nobody listens to the speaker: keep the claim and its proof, move the rest to the notes or to a slide of its own",
		"на слайде %[1]v слов, после %[2]v никто не слушает докладчика: оставь мысль и её доказательство, остальное — в заметки или на отдельный слайд"},
	"flat": {SlideWarning, "the largest text is only %[1]v times the usual one, so nothing is read first: make the main thing at least twice as large",
		"самый крупный текст всего в %[1]v раза больше обычного, взгляду не за что зацепиться: сделай главное хотя бы вдвое крупнее"},
	"nested-cards": {SlideWarning, "%[1]v boxes inside boxes: take the inner ones off, part the content with space or a rule", "плашек внутри плашек: %[1]v. Убери внутренние, разделяй пространством или линейкой"},
}

// smallTextError is the size, on a slide 1920 px wide, under which small type fails the check.
const smallTextError = 23.5

// number is a reading for a sentence: whole when it is whole.
func number(f float64) string {
	if f == math.Trunc(f) {
		return fmt.Sprintf("%.0f", f)
	}
	return fmt.Sprintf("%.1f", f)
}

func wordSlideFindings(raw []rawFinding) []SlideFinding {
	out := []SlideFinding{}
	for _, f := range raw {
		r, ok := slideRules[f.Rule]
		if !ok {
			continue
		}
		level := r.level
		if f.Rule == "small-text" && f.N >= smallTextError {
			level = SlideWarning // a little under the size is a remark, not a refusal
		}
		out = append(out, SlideFinding{Rule: f.Rule, Level: level, Block: f.Block, Text: f.Text, Message: sayReading(locale.Pick(r.en, r.ru), f.N, f.Limit)})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Level == SlideError && out[j].Level != SlideError })
	return out
}

// sayReading puts the numbers into a rule's words; a rule may use none of them.
func sayReading(text string, n, limit float64) string {
	return strings.NewReplacer("%[1]v", number(n), "%[2]v", number(limit), "%%", "%").Replace(text)
}

// compositionLike is how much two compositions share, 0 to 1: of the cells either slide uses, those that hold the same.
func compositionLike(a, b string) float64 {
	if len(a) != len(b) {
		return 0
	}
	used, same := 0, 0.0
	for i := range a {
		if a[i] == '.' && b[i] == '.' {
			continue
		}
		used++
		if a[i] == b[i] {
			same++
		}
	}
	if used < 6 {
		return 0
	}
	return same / float64(used)
}

const (
	// deckAlike is the share from which two slides are one composition to the eye.
	deckAlike = 0.7
	// deckLintMin is how many slides make a deck whose sameness can be judged.
	deckLintMin = 4
)

type factSlide struct {
	Title string
	Facts slideFacts
}

// deckFindings compares the slides with each other.
func deckFindings(slides []factSlide) []SlideFinding {
	out := []SlideFinding{}
	n := len(slides)
	if n < deckLintMin {
		return out
	}
	pick := func(is func(slideFacts) bool) []string {
		names := []string{}
		for _, s := range slides {
			if is(s.Facts) {
				names = append(names, s.Title)
			}
		}
		return names
	}
	add := func(rule, level string, names []string, en, ru string) {
		out = append(out, SlideFinding{Rule: rule, Level: level, Slides: names, Message: locale.Pick(en, ru)})
	}
	// More than a third of the deck.
	often := func(names []string, least int) bool { return len(names) >= least && len(names)*3 > n }

	if names := largestAlike(slides); often(names, 3) {
		add("same-layout", SlideError, names, fmt.Sprintf("%d of %d slides are one composition: give each its own layout (`design layouts deck`), chosen by what the slide says", len(names), n),
			fmt.Sprintf("%d из %d слайдов — одна и та же композиция: дай каждому свой макет (`design layouts deck`) по тому, что он говорит", len(names), n))
	}
	if names := framedAlike(slides); len(names) >= deckLintMin && len(names)*2 > n {
		add("same-frame", SlideError, names, fmt.Sprintf("%d of %d slides are one frame, a title in the same place and everything under it filled with boxes or words: on at least every other slide let one thing (a picture, a number, a chart, a sentence) take the slide, and move the rest to the notes", len(names), n),
			fmt.Sprintf("%d из %d слайдов — один и тот же каркас: заголовок на том же месте, а всё под ним забито плашками или словами. Хотя бы на каждом втором слайде отдай место чему-то одному (картинке, числу, графику, фразе), остальное убери в заметки", len(names), n))
	}
	if names := pick(func(f slideFacts) bool { return f.Cards >= 3 }); often(names, 2) {
		add("card-grid", SlideError, names, fmt.Sprintf("rows of equal boxes on %d of %d slides: keep one at most, turn the others into a list with rules, a table, a chart, steps on a line or one large statement", len(names), n),
			fmt.Sprintf("ряды одинаковых плашек на %d из %d слайдов: оставь не больше одного, остальные преврати в список с линейками, таблицу, график, шаги на линии или одну крупную мысль", len(names), n))
	}
	if names := pick(func(f slideFacts) bool { return f.Kicker != "" }); often(names, 2) {
		add("kicker", SlideError, names, fmt.Sprintf("a small label above the title on %d of %d slides: remove it, the title says it all", len(names), n),
			fmt.Sprintf("мелкая рубрика над заголовком на %d из %d слайдов: убери её, всё говорит заголовок", len(names), n))
	}
	if names := pick(func(f slideFacts) bool { return f.Pills > 0 }); often(names, 2) {
		add("pills", SlideWarning, names, fmt.Sprintf("words in pills on %d of %d slides: write them as plain text or drop them", len(names), n),
			fmt.Sprintf("слова в «таблетках» на %d из %d слайдов: напиши их обычным текстом или убери", len(names), n))
	}
	if names := pick(func(f slideFacts) bool { return f.Tinted }); often(names, 3) {
		add("tinted-titles", SlideWarning, names, fmt.Sprintf("half of the title is coloured on %d of %d slides, so it stresses nothing: keep it for one slide", len(names), n),
			fmt.Sprintf("половина заголовка покрашена на %d из %d слайдов, и это уже ничего не выделяет: оставь на одном", len(names), n))
	}
	out = append(out, titleFindings(slides)...)
	return out
}

const (
	// A slide is filled when boxes take this share of it under the title, or it holds this many words.
	filledBoxes = 40
	filledWords = 60
)

// framedAlike are the slides whose title stands in the deck's usual place at the top and whose rest is filled up. The boxes
// may be cut differently on every slide (largestAlike does not see them as one), and to the eye it is still one slide.
func framedAlike(slides []factSlide) []string {
	top := topTitles(slides)
	if len(top) == 0 {
		return nil
	}
	at := func(of func(slideFacts) int) int {
		values := make([]int, len(top))
		for i, s := range top {
			values[i] = of(s.Facts)
		}
		sort.Ints(values)
		return values[len(values)/2]
	}
	x, y := at(func(f slideFacts) int { return f.TitleX }), at(func(f slideFacts) int { return f.TitleY })
	near := func(a, b, slack int) bool { return a-b <= slack && b-a <= slack }
	var names []string
	for _, s := range top {
		f := s.Facts
		if near(f.TitleX, x, 24) && near(f.TitleY, y, 40) && (f.Boxed >= filledBoxes || f.Words > filledWords) {
			names = append(names, s.Title)
		}
	}
	return names
}

// topTitles are the slides with a title at the top left. A cover, a statement and a number put their large text elsewhere.
func topTitles(slides []factSlide) []factSlide {
	var top []factSlide
	for _, s := range slides {
		f := s.Facts
		if f.TitleY >= 0 && f.TitleY < 260 && f.TitleX < 400 && f.TitleSize < 120 && !f.TitleCentered {
			top = append(top, s)
		}
	}
	return top
}

// largestAlike is the largest set of slides that share one slide's composition, in the deck's order.
func largestAlike(slides []factSlide) []string {
	var best []string
	for _, a := range slides {
		var names []string
		for _, b := range slides {
			if compositionLike(a.Facts.Cells, b.Facts.Cells) >= deckAlike {
				names = append(names, b.Title)
			}
		}
		if len(names) > len(best) {
			best = names
		}
	}
	return best
}

// titleFindings: the titles at the top of the slides start at one left edge and have one size, or they jump as the
// slides turn.
func titleFindings(slides []factSlide) []SlideFinding {
	top := topTitles(slides)
	if len(top) < 3 {
		return nil
	}
	out := []SlideFinding{}
	odd := func(rule string, of func(slideFacts) int, slack int, en, ru string) {
		values := make([]int, len(top))
		for i, s := range top {
			values[i] = of(s.Facts)
		}
		sort.Ints(values)
		mid := values[len(values)/2]
		var names []string
		for _, s := range top {
			if d := of(s.Facts) - mid; d > slack || d < -slack {
				names = append(names, s.Title)
			}
		}
		if len(names) > 0 {
			out = append(out, SlideFinding{Rule: rule, Level: SlideWarning, Slides: names, Message: fmt.Sprintf(locale.Pick(en, ru), mid)})
		}
	}
	odd("title-margin", func(f slideFacts) int { return f.TitleX }, 14, "the title starts off the deck's left margin (%d px on the others)", "заголовок стоит не на общем левом поле (на остальных %d px)")
	odd("title-size", func(f slideFacts) int { return f.TitleSize }, 14, "the title is of another size than on the others (%d px)", "кегль заголовка не как на остальных (%d px)")
	return out
}

// hasSlideError says a finding fails the check.
func hasSlideError(list []SlideFinding) bool {
	for _, f := range list {
		if f.Level == SlideError {
			return true
		}
	}
	return false
}

// SlideErrors counts the findings of a report that fail the check. With boards named (by file or title) only theirs
// count: an edit of one slide does not answer for the rest of an old deck.
func (r AgentReport) SlideErrors(boards ...string) int {
	n := 0
	count := func(list []SlideFinding) {
		for _, f := range list {
			if f.Level == SlideError {
				n++
			}
		}
	}
	if len(boards) == 0 {
		count(r.Deck)
	}
	for _, b := range r.Boards {
		if len(boards) == 0 || slices.Contains(boards, b.Path) || slices.Contains(boards, b.Title) {
			count(b.Findings)
		}
	}
	return n
}

const (
	sheetName  = "deck.jpg"
	sheetThumb = 640
	sheetGap   = 16
)

// writeDeckSheet draws the deck's pictures on one sheet, three in a row: sameness is seen there and not on a slide.
func writeDeckSheet(dir string, files []string) bool {
	if len(files) < 2 {
		return false
	}
	thumbs := make([]*picture.RGBA, 0, len(files))
	cell := 0
	for _, name := range files {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return false
		}
		img, err := jpeg.Decode(f)
		_ = f.Close()
		if err != nil {
			return false
		}
		t := shrink(img, sheetThumb)
		cell = max(cell, t.Bounds().Dy())
		thumbs = append(thumbs, t)
	}
	const cols = 3
	rows := (len(thumbs) + cols - 1) / cols
	sheet := picture.NewRGBA(picture.Rect(0, 0, cols*(sheetThumb+sheetGap)+sheetGap, rows*(cell+sheetGap)+sheetGap))
	draw.Draw(sheet, sheet.Bounds(), picture.NewUniform(color.RGBA{0x77, 0x77, 0x77, 0xff}), picture.Point{}, draw.Src)
	for i, t := range thumbs {
		at := picture.Pt(sheetGap+(i%cols)*(sheetThumb+sheetGap), sheetGap+(i/cols)*(cell+sheetGap))
		draw.Draw(sheet, picture.Rectangle{Min: at, Max: at.Add(t.Bounds().Size())}, t, picture.Point{}, draw.Src)
	}
	out, err := os.Create(filepath.Join(dir, sheetName))
	if err != nil {
		return false
	}
	err = jpeg.Encode(out, sheet, &jpeg.Options{Quality: 82})
	return out.Close() == nil && err == nil
}

// shrink scales a picture down to a width by averaging the pixels a pixel stands for.
func shrink(src picture.Image, width int) *picture.RGBA {
	b := src.Bounds()
	if b.Dx() <= width {
		width = b.Dx()
	}
	height := max(1, b.Dy()*width/b.Dx())
	full := picture.NewRGBA(picture.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(full, full.Bounds(), src, b.Min, draw.Src)
	out := picture.NewRGBA(picture.Rect(0, 0, width, height))
	for y := range height {
		y0, y1 := y*b.Dy()/height, max((y+1)*b.Dy()/height, y*b.Dy()/height+1)
		for x := range width {
			x0, x1 := x*b.Dx()/width, max((x+1)*b.Dx()/width, x*b.Dx()/width+1)
			var sum [3]int
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					i := full.PixOffset(sx, sy)
					for c := range 3 {
						sum[c] += int(full.Pix[i+c])
					}
				}
			}
			n := (y1 - y0) * (x1 - x0)
			out.SetRGBA(x, y, color.RGBA{uint8(sum[0] / n), uint8(sum[1] / n), uint8(sum[2] / n), 0xff}) //nolint:gosec // an average of bytes is a byte
		}
	}
	return out
}
