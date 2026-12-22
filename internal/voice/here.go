package voice

import (
	"context"
	"slices"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/voice/cloud"
)

// A recording the ChatGPT plan could not recognize (no sign-in, a refused one, the limit, no answer) is recognized by the
// machine's own model when that is ready. The audio then goes nowhere it was not agreed to go: the own model is in place
// and sends nothing out, while another cloud or a paid key would be the person's to pick. The page is told each time, by
// the notice "local".

// noticeHere is the code of that notice; its reason is why.
const noticeHere = "local"

// hereFor are the failures of the plan the own model makes up for.
var hereFor = []string{cloud.NoticeNone, cloud.NoticeLogin, cloud.NoticeLimit, cloud.NoticeClosed, cloud.NoticeLost}

var (
	msgHereNoLogin = locale.T("This machine is not signed in to ChatGPT, so its own model recognizes. To sign in: Settings, Agents, Codex.",
		"На этой машине нет входа в ChatGPT, поэтому распознаёт её собственная модель. Войти: «Настройки», «Агенты», Codex.")
	msgHere = locale.T("ChatGPT could not recognize, so the machine's own model does.",
		"ChatGPT не смог распознать, поэтому распознаёт собственная модель машины.")
)

func (s *Server) here() bool { return s.cfg.Here != nil && s.cfg.Here() }

// signedIn says the engine has what it is asked with.
func (s *Server) signedIn(engine string) bool {
	if s.cfg.Credentials == nil {
		return false
	}
	key, _, err := s.cfg.Credentials(engine)
	return err == nil && key != ""
}

// hereNotice is the notice; a page that does not know its code shows the message.
func hereNotice(why string) *jsvalue.Object {
	text := msgHere
	if why == cloud.NoticeNone {
		text = msgHereNoLogin
	}
	return jsvalue.NewObject("type", "notice", "code", noticeHere, "message", text.String(), "reason", why)
}

// orHere is fn with the machine's own model behind it: the recording is held until fn has its text, and what fn could
// not recognize is recognized here once it has ended.
func (s *Server) orHere(fn cloud.Func) cloud.Func {
	return func(ctx context.Context, opts cloud.Options, audio <-chan []byte, ev cloud.Events) {
		var held [][]byte
		passed, over, gone := make(chan []byte), make(chan struct{}), make(chan struct{})
		go func() {
			defer close(over)
			defer close(passed)
			for b := range audio {
				held = append(held, b)
				select {
				case passed <- b:
				case <-gone: // fn has given up: the rest is only held
				case <-ctx.Done():
				}
			}
		}()
		failed, why, message := false, "", ""
		first := ev
		first.Fail = func(w, m string) { failed, why, message = true, w, m }
		fn(ctx, opts, passed, first)
		close(gone)
		if !failed || ctx.Err() != nil {
			return
		}
		if !slices.Contains(hereFor, why) || !s.here() {
			ev.Fail(why, message)
			return
		}
		select {
		case <-over:
		case <-ctx.Done():
			return
		}
		ev.Here(why)
		text, _, err := s.recognize(ctx, slices.Concat(held...), opts.Lang, "")
		switch {
		case ctx.Err() != nil:
		case err != nil: // the plan's own failure is the one the person can do something about
			ev.Fail(why, message)
		default:
			ev.Final(text)
		}
	}
}
