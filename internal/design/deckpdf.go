package design

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// PDF: one page per slide, the page the size of the slide. The boards are shown in one print page, each in an iframe
// of its own size, and the browser prints it. When that does not give a page per slide (a board that prints
// differently from how it shows), the slides are printed as pictures instead.

func init() {
	RegisterDeckExporter(DeckExportPDF, DeckExporter{Needs: []string{"chrome"}, Ext: "pdf", Run: runDeckPDF})
}

// pxToInch is the browser's CSS pixel in inches.
const pxToInch = 1.0 / 96.0

// deckFramesAtOnce is how many boards of the print page load side by side: enough to be quick, few enough that a big
// deck does not starve its own fonts and pictures.
const deckFramesAtOnce = 4

// deckPrintPage is the page that holds every slide as an empty frame. The page is from the library's own server, so the
// script can reach into the frames; each is given its board when its turn comes (pdfByFrames).
func deckPrintPage(slides []deckSlideSrc) string {
	var body strings.Builder
	for _, sl := range slides {
		fmt.Fprintf(&body, `<iframe style="width:%dpx;height:%dpx"></iframe>`, sl.W, sl.H)
	}
	return "<!doctype html><meta charset=utf-8><title>deck</title><style>html,body{margin:0;padding:0;background:#fff}" +
		"iframe{display:block;border:0;overflow:hidden;break-after:page;page-break-after:always}iframe:last-child{break-after:auto;page-break-after:auto}" +
		"</style>" + body.String()
}

// deckPageSizes gives every frame a print page of its slide's size.
func deckPageSizes(slides []deckSlideSrc) string {
	var css strings.Builder
	for i, sl := range slides {
		fmt.Fprintf(&css, "@page s%d{size:%dpx %dpx;margin:0}iframe:nth-of-type(%d){page:s%d}", i, sl.W, sl.H, i+1, i)
	}
	return "(() => { const s = document.createElement('style'); s.textContent = " + jsString(css.String()) + "; document.head.append(s); return true; })()"
}

// deckPDFPages counts the pages of a PDF: its page objects.
var deckPDFPage = regexp.MustCompile(`/Type\s*/Page[^s]`)

func deckPDFPages(pdf []byte) int { return len(deckPDFPage.FindAll(pdf, -1)) }

var (
	pdfObject   = regexp.MustCompile(`(?:^|\n)(\d+) 0 obj`)
	pdfContents = regexp.MustCompile(`/Contents (\d+) 0 R`)
	pdfLength   = regexp.MustCompile(`/Length (\d+)`)
	pdfPaint    = regexp.MustCompile(`(?m)(?:^|\s)(Do|T[jJ]|sh|[fFSsBb]\*?)\s*$`)
)

// deckPDFBlanks are the pages of a PDF (from 0) nothing is painted on but its ground.
func deckPDFBlanks(pdf []byte) []int {
	at := map[string]int{}
	for _, m := range pdfObject.FindAllSubmatchIndex(pdf, -1) {
		at[string(pdf[m[2]:m[3]])] = m[1]
	}
	var blanks []int
	for i, m := range deckPDFPage.FindAllIndex(pdf, -1) {
		page := pdf[m[0]:]
		if end := bytes.Index(page, []byte("endobj")); end >= 0 {
			page = page[:end]
		}
		c := pdfContents.FindSubmatch(page)
		if c == nil {
			blanks = append(blanks, i)
			continue
		}
		stream := pdf[at[string(c[1])]:]
		head, body, _ := bytes.Cut(stream, []byte("stream\n"))
		if n := pdfLength.FindSubmatch(head); n != nil {
			if size, _ := strconv.Atoi(string(n[1])); size < len(body) {
				body = body[:size]
			}
		}
		if bytes.Contains(head, []byte("/FlateDecode")) {
			r, err := zlib.NewReader(bytes.NewReader(body))
			if err != nil {
				continue
			}
			body, _ = io.ReadAll(r)
		}
		seen, grounds := false, 0
		for _, op := range pdfPaint.FindAllSubmatch(body, -1) {
			if o := string(op[1]); o == "Do" || o == "Tj" || o == "TJ" || o == "sh" {
				seen = true
				break
			}
			grounds++
		}
		if !seen && grounds <= 2 {
			blanks = append(blanks, i)
		}
	}
	return blanks
}

// deckSaysWords tells for each frame of the print page whether its board has words to show.
const deckSaysWords = `[...document.querySelectorAll('iframe')].map((f) => { const b = f.contentDocument && f.contentDocument.body; return !!b && b.innerText.trim() !== ''; })`

// lostPages says whether a board with words came out as an empty page.
func lostPages(tab *deckTab, pdf []byte) (bool, error) {
	blanks := deckPDFBlanks(pdf)
	if len(blanks) == 0 {
		return false, nil
	}
	v, err := tab.eval(deckSaysWords)
	if err != nil {
		return false, err
	}
	words, _ := v.([]any)
	return slices.ContainsFunc(blanks, func(i int) bool { return i < len(words) && words[i] == true }), nil
}

func printOptions(w, h int) map[string]any {
	return map[string]any{
		"paperWidth": float64(w) * pxToInch, "paperHeight": float64(h) * pxToInch,
		"marginTop": 0, "marginBottom": 0, "marginLeft": 0, "marginRight": 0,
		"printBackground": true, "preferCSSPageSize": true, "displayHeaderFooter": false,
	}
}

func printToPDF(tab *deckTab, w, h int) ([]byte, error) {
	r, err := tab.within("Page.printToPDF", printOptions(w, h), deckLongCall)
	if err != nil {
		return nil, err
	}
	data, _ := r["data"].(string)
	if data == "" {
		return nil, errors.New("the browser gave no PDF")
	}
	return base64.StdEncoding.DecodeString(data)
}

// frameSlides loads the boards from..to into their frames of the print page and waits until they are whole. The window
// is as tall as the boards together, so that what shows itself when it comes into view is in view. A fluid board's
// frame grows to what it shows.
func frameSlides(ctx context.Context, sh *deckShooter, tab *deckTab, slides []deckSlideSrc, from, to int, run DeckExportRun) error {
	w, h := 0, 0
	for _, sl := range slides[from:to] {
		w, h = max(w, sl.W), h+sl.H
	}
	if err := tab.view(w, min(h, deckFluidMax), 1); err != nil {
		return err
	}
	var set strings.Builder
	set.WriteString("(() => { const f = document.querySelectorAll('iframe');")
	for i := from; i < to; i++ {
		fmt.Fprintf(&set, "f[%d].src=%s;", i, jsString(sh.url(slides[i])))
	}
	fmt.Fprintf(&set, "f[%d].scrollIntoView(); return true; })()", from)
	if _, err := tab.eval(set.String()); err != nil {
		return err
	}
	windows := fmt.Sprintf("[...document.querySelectorAll('iframe')].slice(%d,%d).map((f) => f.contentWindow)", from, to)
	lacks, err := tab.settle(ctx, windows)
	if err != nil {
		return fmt.Errorf("%s: %w", slideRange(slides[from:to]), err)
	}
	v, err := tab.eval("[...document.querySelectorAll('iframe')].slice(" + strconv.Itoa(from) + "," + strconv.Itoa(to) +
		").map((f) => { const document = f.contentDocument; return " + deckPageHeight + "; })")
	if err != nil {
		return err
	}
	heights, _ := v.([]any)
	grown := false
	for i := from; i < to && i-from < len(heights); i++ {
		if tall, _ := heights[i-from].(float64); slides[i].Fluid && int(tall) > slides[i].H {
			slides[i].H, grown = min(int(tall), deckFluidMax), true
			if _, err := tab.eval(fmt.Sprintf("document.querySelectorAll('iframe')[%d].style.height='%dpx';true", i, slides[i].H)); err != nil {
				return err
			}
		}
	}
	if grown {
		if lacks, err = tab.settle(ctx, windows); err != nil {
			return fmt.Errorf("%s: %w", slideRange(slides[from:to]), err)
		}
	}
	missing := tab.net.missing()
	named := false
	for _, sl := range slides[from:to] {
		var its []deckRequest
		for _, m := range missing {
			if m.doc == sh.url(sl) {
				its = append(its, m)
			}
		}
		named = named || len(its) > 0
		run.lacking(sl.Title, its, nil)
	}
	if !named {
		run.lacking(slideRange(slides[from:to]), missing, lacks)
	}
	tab.net.reset()
	return nil
}

// slideRange names the slides loaded together.
func slideRange(slides []deckSlideSrc) string {
	if len(slides) == 1 {
		return slides[0].Title
	}
	return slides[0].Title + " – " + slides[len(slides)-1].Title
}

// deckGroup are the slides from..to of a deck.
type deckGroup struct{ from, to int }

// pdfByFrames prints the boards where they stand; nil, nil when the result is not a page per slide. at follows which
// boards are being loaded (past the last one: printed). The ones it stands at from an earlier try that hung are loaded
// one at a time, so that a second silence is of one slide.
func pdfByFrames(ctx context.Context, tab *deckTab, slides []deckSlideSrc, run DeckExportRun, at *deckGroup) ([]byte, error) {
	sh, hung := tab.s, *at
	*at = deckGroup{0, 1}
	if err := tab.view(slides[0].W, slides[0].H, 1); err != nil {
		return nil, err
	}
	// Any page of the library's server is of its origin, which lets the script reach into the frames.
	if err := tab.visit(sh.url(slides[0])); err != nil {
		return nil, err
	}
	// Its page must be read to the end first: a document is not written into a page whose reading was broken off.
	if err := tab.parsed(ctx); err != nil {
		return nil, err
	}
	if err := tab.watch(); err != nil {
		return nil, err
	}
	if _, err := tab.eval("document.open();document.write(" + jsString(deckPrintPage(slides)) + ");document.close();true"); err != nil {
		return nil, err
	}
	tab.net.reset()
	for from, to := 0, 0; from < len(slides); from = to {
		to = min(from+deckFramesAtOnce, len(slides))
		if from >= hung.from && from < hung.to {
			to = from + 1
		}
		*at = deckGroup{from, to}
		run.at(from+1, len(slides))
		if err := frameSlides(ctx, sh, tab, slides, from, to, run); err != nil {
			return nil, err
		}
		run.Progress(0.8 * float64(to) / float64(len(slides)))
	}
	*at = deckGroup{len(slides), len(slides)}
	run.at(0, 0)
	if _, err := tab.eval(deckPageSizes(slides)); err != nil {
		return nil, err
	}
	pdf, err := printToPDF(tab, slides[0].W, slides[0].H)
	if err != nil {
		return nil, err
	}
	if deckPDFPages(pdf) != len(slides) {
		return nil, nil
	}
	if lost, err := lostPages(tab, pdf); err != nil || lost {
		return nil, err
	}
	return pdf, nil
}

// pdfByPictures prints the slides as pictures, a page each, when the boards would not print as they show.
func pdfByPictures(ctx context.Context, st *deckStage, slides []deckSlideSrc, run DeckExportRun) ([]byte, error) {
	var css, body strings.Builder
	css.WriteString("html,body{margin:0;padding:0}img{display:block;break-after:page;page-break-after:always}img:last-child{break-after:auto;page-break-after:auto}")
	for i := range slides {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pic, err := run.slidePNG(ctx, st, i, slides)
		if err != nil {
			return nil, err
		}
		sl := slides[i]
		fmt.Fprintf(&css, "@page s%d{size:%dpx %dpx;margin:0}.s%d{page:s%d;width:%dpx;height:%dpx}", i, sl.W, sl.H, i, i, sl.W, sl.H)
		fmt.Fprintf(&body, `<img class="s%d" src="data:image/png;base64,%s">`, i, base64.StdEncoding.EncodeToString(pic))
		run.Progress(0.1 + 0.6*float64(i+1)/float64(len(slides)))
	}
	run.at(0, 0)
	tab, err := st.open()
	if err != nil {
		return nil, err
	}
	// What follows is of the whole deck and takes as long as the deck is big.
	tab.wait = deckLongCall
	if err := tab.view(slides[0].W, slides[0].H, 1); err != nil {
		return nil, err
	}
	doc := "<!doctype html><meta charset=utf-8><style>" + css.String() + "</style>" + body.String()
	if _, err := tab.eval("document.open();document.write(" + jsString(doc) + ");document.close();new Promise((ok)=>setTimeout(()=>ok(true),300))"); err != nil {
		return nil, err
	}
	pdf, err := printToPDF(tab, slides[0].W, slides[0].H)
	if err != nil {
		return nil, err
	}
	if n := deckPDFPages(pdf); n != len(slides) {
		return nil, errors.New(locale.Pick("The PDF came out with "+strconv.Itoa(n)+" pages for "+strconv.Itoa(len(slides))+" slides",
			"В PDF получилось страниц: "+strconv.Itoa(n)+", слайдов: "+strconv.Itoa(len(slides))))
	}
	return pdf, nil
}

func runDeckPDF(ctx context.Context, run DeckExportRun) error {
	slides, err := run.L.runSlides(run)
	if err != nil {
		return err
	}
	st := run.stage(ctx)
	defer st.close()
	var pdf []byte
	if run.Board != "" && run.View != nil {
		err := run.slide(st, 0, 1, slides[0].Title, func(tab *deckTab) (err error) {
			if pdf, err = viewPDF(ctx, tab, slides[0], run); err != nil {
				err = fmt.Errorf("%s: %w", slides[0].Title, err)
			}
			return err
		})
		if err != nil {
			return err
		}
		return os.WriteFile(run.Out, pdf, 0o666)
	}
	var at deckGroup
	err = st.twice("pdf", func(tab *deckTab) (err error) {
		pdf, err = pdfByFrames(ctx, tab, slides, run, &at)
		if at.from == len(slides) && deckStalled(err) && ctx.Err() == nil {
			// Every board was there and the print of them all is what hung: they are printed as pictures, one by one.
			pdf, err = nil, nil
			defer st.drop()
		}
		return err
	})
	if deckStalled(err) {
		return deckStallError(at.from, len(slides), slideRange(slides[at.from:at.to]), err)
	}
	if err != nil {
		return err
	}
	if pdf == nil {
		if pdf, err = pdfByPictures(ctx, st, slides, run); err != nil {
			return err
		}
		if run.Note != nil {
			run.Note(locale.Pick("the slides are in the PDF as pictures: their text cannot be selected or searched",
				"слайды вошли в PDF картинками: текст в них нельзя выделить и найти"))
		}
	}
	return os.WriteFile(run.Out, pdf, 0o666)
}
