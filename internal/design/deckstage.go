package design

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/ly-solutions/harnessly/internal/locale"
)

// Where an export draws its slides, and what it does with one that hangs. A page may stop answering for good: a script
// that never ends, a promise that never comes, a page that crashed. Such a slide is tried once more in a fresh tab of a
// fresh browser (a hung page may hold the old one), and when it hangs again the export ends and names it.

// deckStallWait is how long a slide's page may leave one call unanswered: the first time, and in the fresh tab.
var deckStallWait = [2]time.Duration{30 * time.Second, 35 * time.Second}

// errBoardSilent: a script in the frame of a board did not come to its end.
var errBoardSilent = errors.New("the board does not answer")

// deckStalled says that an error is a silence of the browser, not something the slide or the machine said.
func deckStalled(err error) bool {
	return errors.Is(err, errCDPTimeout) || errors.Is(err, errCDPTargetGone) || errors.Is(err, errCDPClosed) || errors.Is(err, errBoardSilent)
}

// deckNoBrowser is a browser that did not start or gave no tab: nothing any slide could cause.
type deckNoBrowser struct{ why error }

func (e *deckNoBrowser) Error() string {
	return locale.Pick("the browser did not start on this machine, no slide was opened. `harnessly doctor render` shows what is wrong",
		"браузер на этой машине не запустился, ни один слайд не открыт. Что не так, покажет `harnessly doctor render`")
}

// deckStage is the browser and the tab of a job, opened when they are needed.
type deckStage struct {
	l        *Library
	ctx      context.Context
	artifact string
	// prepare makes a new tab ready for the slides; may be nil.
	prepare func(*deckTab) error
	tab     *deckTab
	done    func()
}

func (r DeckExportRun) stage(ctx context.Context) *deckStage {
	return &deckStage{l: r.L, ctx: ctx, artifact: r.Artifact}
}

// open is the stage's tab, a new one when there is none.
func (s *deckStage) open() (*deckTab, error) {
	if s.tab != nil {
		return s.tab, nil
	}
	sh, done, err := s.l.exportShooter(s.ctx, s.artifact)
	if err != nil {
		return nil, err
	}
	tab, err := sh.tab()
	if err != nil && s.ctx.Err() == nil {
		err = &deckNoBrowser{err}
	}
	if err == nil && s.prepare != nil {
		tab.wait = deckStallWait[0]
		err = s.prepare(tab)
	}
	if err != nil {
		sh.br.kill(errCDPClosed)
		done()
		return nil, err
	}
	s.tab, s.done = tab, done
	return tab, nil
}

// drop throws the tab away with its browser, which may be past answering.
func (s *deckStage) drop() {
	if s.tab != nil {
		s.tab.s.br.kill(errCDPClosed)
	}
	s.close()
}

func (s *deckStage) close() {
	if s.done != nil {
		s.done()
	}
	s.tab, s.done = nil, nil
}

// twice runs draw in the stage's tab, and once more in a fresh one when the browser went silent or did not start. The
// error of a second silence is that silence (deckStalled), of a second start a *deckNoBrowser.
func (s *deckStage) twice(what string, draw func(tab *deckTab) error) error {
	var err error
	for _, wait := range deckStallWait {
		var tab *deckTab
		if tab, err = s.open(); err == nil {
			tab.wait = wait
			err = draw(tab)
		}
		why := err
		var none *deckNoBrowser
		if errors.As(err, &none) {
			why = none.why
		} else if err == nil || !deckStalled(err) {
			return err
		}
		if gone := s.ctx.Err(); gone != nil {
			return gone
		}
		if s.l.cfg.Log != nil {
			s.l.cfg.Log("warn", "deck export: no answer from the browser", fmt.Errorf("%s: %w", what, why))
		}
		s.drop()
	}
	return err
}

// slide draws the i-th (from 0) of n slides: the job is told which one it is at, and a slide that hangs ends the export
// by its name.
func (r DeckExportRun) slide(s *deckStage, i, n int, title string, draw func(tab *deckTab) error) error {
	r.at(i+1, n)
	err := s.twice(title, draw)
	if deckStalled(err) {
		return deckStallError(i, n, title, err)
	}
	return err
}

// at tells the job which slide it is at, of how many; 0 for none.
func (r DeckExportRun) at(slide, of int) {
	if r.At != nil {
		r.At(slide, of)
	}
}

// deckStallError is what the person is told of a slide that hung twice; n is 0 when its number says nothing.
func deckStallError(i, n int, title string, err error) error {
	en, ru := "slide «"+title+"»", "слайд «"+title+"»"
	if n > 1 {
		at, of := strconv.Itoa(i+1), strconv.Itoa(n)
		en, ru = "slide "+at+" of "+of+" «"+title+"»", "слайд "+at+" из "+of+" «"+title+"»"
	}
	if errors.Is(err, errCDPTargetGone) || errors.Is(err, errCDPClosed) {
		return errors.New(locale.Pick(en+" crashes the browser, also in a fresh tab. It may be too heavy: make its pictures or effects smaller",
			ru+" роняет браузер, и в новой вкладке тоже. Возможно, он слишком тяжёлый: уменьшите картинки или эффекты"))
	}
	return errors.New(locale.Pick(en+" does not answer, also in a fresh tab. Look for a script on it that never ends",
		ru+" не отвечает, и в новой вкладке тоже. Проверьте, нет ли на нём скрипта, который не заканчивается"))
}
