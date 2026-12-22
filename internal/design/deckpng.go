package design

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// PNG: a picture of every slide at its own size (at least 1920 px wide), in a zip named by the slide's place and title;
// one board asked for is one picture.

func init() {
	RegisterDeckExporter(DeckExportPNG, DeckExporter{Needs: []string{"chrome"}, Ext: "zip", Run: runDeckPNG})
}

var deckSlug = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// deckSlideFile is the name of a slide's picture: 01-title.png.
func deckSlideFile(i int, title, ext string) string {
	slug := strings.Trim(deckSlug.ReplaceAllString(strings.ToLower(title), "-"), "-")
	if r := []rune(slug); len(r) > 40 {
		slug = strings.Trim(string(r[:40]), "-")
	}
	if slug == "" {
		return fmt.Sprintf("%02d.%s", i+1, ext)
	}
	return fmt.Sprintf("%02d-%s.%s", i+1, slug, ext)
}

// slidePNG is the picture of the i-th slide. A slide without a height of its own is given the one it was drawn at.
func (r DeckExportRun) slidePNG(ctx context.Context, st *deckStage, i int, slides []deckSlideSrc) (pic []byte, err error) {
	sl := &slides[i]
	err = r.slide(st, i, len(slides), sl.Title, func(tab *deckTab) (err error) {
		if err = r.show(ctx, tab, sl, deckScale(sl.W)); err != nil {
			return err
		}
		if pic, err = tab.png(); err != nil {
			err = fmt.Errorf("%s: %w", sl.Title, err)
		}
		return err
	})
	return pic, err
}

func runDeckPNG(ctx context.Context, run DeckExportRun) error {
	slides, err := run.L.runSlides(run)
	if err != nil {
		return err
	}
	st := run.stage(ctx)
	defer st.close()
	// One board is one picture, as tall as its page: no zip around it.
	if run.Board != "" {
		var pic []byte
		if run.View == nil {
			pic, err = run.slidePNG(ctx, st, 0, slides)
		} else {
			err = run.slide(st, 0, 1, slides[0].Title, func(tab *deckTab) (err error) {
				if pic, _, err = tab.viewPNG(ctx, slides[0], *run.View); err != nil {
					err = fmt.Errorf("%s: %w", slides[0].Title, err)
				}
				return err
			})
		}
		if err != nil {
			return err
		}
		return os.WriteFile(run.Out, pic, 0o666)
	}
	out, err := os.Create(run.Out)
	if err != nil {
		return err
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	for i, sl := range slides {
		if err := ctx.Err(); err != nil {
			return err
		}
		pic, err := run.slidePNG(ctx, st, i, slides)
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: deckSlideFile(i, sl.Title, "png"), Method: zip.Deflate, Modified: time.Now()})
		if err != nil {
			return err
		}
		if _, err := w.Write(pic); err != nil {
			return err
		}
		run.Progress(float64(i+1) / float64(len(slides)))
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return out.Close()
}
