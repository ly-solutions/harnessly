package wire

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsonlog"
	"github.com/ly-solutions/harnessly/internal/voice/dict"
)

// ErrVoiceUnavailable is a machine that cannot recognize speech right now (no decoder, no recognition service); the
// page is told unsupported. Any other error of Server.Voice is a recording that failed: internal.
var ErrVoiceUnavailable = errors.New("voice: not available on this machine")

// VoiceFailure is a recording that failed for a reason the person can act on (no key saved for the recognition model
// they picked, a recording the decoder cannot read, the service restarting). Message is worded for them; the answer is
// still the protocol's internal refusal, with the words beside the code (like a files page's refusal).
type VoiceFailure struct {
	Message string
	// Reason is set when the ChatGPT plan is what could not recognize.
	Reason VoiceReason
}

// VoiceReason is why the ChatGPT plan did not recognize: the page has a way on for each (a sign-in, another model, a
// second try).
type VoiceReason string

const (
	VoiceNoLogin VoiceReason = "no-login" // the machine has no sign-in of Codex by a plan
	VoiceLogin   VoiceReason = "login"    // the sign-in was refused
	VoiceLimit   VoiceReason = "limit"    // the plan's limit is reached
	VoiceClosed  VoiceReason = "closed"   // OpenAI does not let this machine or account dictate
	VoiceLost    VoiceReason = "lost"     // no answer: the network, or OpenAI itself
)

var VoiceReasons = []VoiceReason{VoiceNoLogin, VoiceLogin, VoiceLimit, VoiceClosed, VoiceLost}

// voiceCodes are the protocol's codes of the reasons, which a page that does not read a reason knows as well.
var voiceCodes = map[VoiceReason]RefuseCode{VoiceNoLogin: RefuseConflict, VoiceLogin: RefuseConflict, VoiceLimit: RefuseRateLimited}

func (e *VoiceFailure) Error() string { return e.Message }

// VoiceRefusal is the answer of the voice page when a recording failed: the code of the protocol and, when the machine
// knows it, why, in words for the person. An empty Message is a failure without words: the page says its own.
type VoiceRefusal struct {
	R       ResultKind `json:"r"`
	Code    RefuseCode `json:"code"`
	Message string     `json:"message,omitempty"`
	// Reason goes out to a page that reads it (CapVoiceReason).
	Reason VoiceReason `json:"reason,omitempty"`
}

func (v VoiceRefusal) Validate() error {
	return errors.Join(in("r", v.R, []ResultKind{ResultRefused}), in("code", v.Code, RefuseCodes), voiceReason("reason", v.Reason))
}

func voiceReason(path string, r VoiceReason) error {
	if r == "" {
		return nil
	}
	return in(path, r, VoiceReasons)
}

// VoiceBodyMax is the largest recording POST /api/v2/voice takes, in bytes: some ten minutes of speech in a compressed
// container.
const VoiceBodyMax = 20 << 20

// VoiceBudget is how long a recording may take to come and to be recognized: it is recognized piece by piece, some
// seconds for each quarter of a minute, so a long one takes minutes on a busy machine.
const VoiceBudget = 5 * time.Minute

// VoiceLangs are the languages a recording may be recognized in; "" is ru.
var VoiceLangs = []string{"ru", "en", "auto"}

// Transcript is the answer of POST /api/v2/voice: what was said, empty for silence.
type Transcript struct {
	Text string `json:"text"`
	// Here is why the machine's own model recognized the recording in place of the ChatGPT plan, "" when the picked model
	// did. It goes out to a page that reads it (CapVoiceReason).
	Here VoiceReason `json:"here,omitempty"`
}

func (t Transcript) Validate() error { return voiceReason("here", t.Here) }

// voice serves POST /api/v2/voice?lang=ru|en|auto: the body is a recording (webm/opus, mp4/aac, wav, whatever the
// decoder reads), the answer its text.
func (s *Server) voice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.Voice == nil {
		refuse(w, RefuseNotFound)
		return
	}
	lang := r.URL.Query().Get("lang")
	if lang == "" {
		lang = "ru"
	}
	ok := false
	for _, l := range VoiceLangs {
		ok = ok || l == lang
	}
	if !ok || r.ContentLength == 0 {
		refuse(w, RefuseBadRequest)
		return
	}
	if r.ContentLength > VoiceBodyMax {
		refuse(w, RefuseAttachmentTooLarge)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), VoiceBudget)
	defer cancel()
	body := &countingReader{r: http.MaxBytesReader(w, r.Body, VoiceBodyMax)}
	reads := slices.Contains(capNames(r), string(CapVoiceReason))
	said, err := s.Voice(ctx, body, lang, s.voiceEngine(r))
	switch {
	case err == nil && body.n == 0:
		refuse(w, RefuseBadRequest)
	case err == nil:
		said.Text = s.inPersonsWords(r, said.Text)
		if !reads {
			said.Here = ""
		}
		s.writeChecked(w, r, said)
	case errors.Is(err, ErrVoiceUnavailable):
		refuse(w, RefuseUnsupported)
	case errors.Is(err, context.DeadlineExceeded):
		refuse(w, RefuseTimeout)
	default:
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			refuse(w, RefuseAttachmentTooLarge)
			return
		}
		jsonlog.Log("warn", "v2: a recording was not recognized", jsonlog.F{K: "error", V: err.Error()})
		var failed *VoiceFailure
		if errors.As(err, &failed) && failed.Message != "" {
			no := VoiceRefusal{R: ResultRefused, Code: RefuseInternal, Message: failed.Message}
			if code, known := voiceCodes[failed.Reason]; known {
				no.Code = code
			}
			if reads {
				no.Reason = failed.Reason
			}
			status := refusalStatus[no.Code]
			if no.Code == RefuseRateLimited {
				status = http.StatusTooManyRequests
			}
			writeJSON(w, status, no)
			return
		}
		refuse(w, RefuseInternal)
	}
}

// countingReader counts what the recording held, so an empty body is told from silence.
type countingReader struct {
	r interface{ Read([]byte) (int, error) }
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// voiceEngine is the recognition model the person picked for dictation (Settings → Voice): a recording sent whole is
// recognized by the same one as the live dictation, "" (the machine's own) without settings to read.
func (s *Server) voiceEngine(r *http.Request) string {
	p, ok := s.personOf(r)
	if !ok {
		return ""
	}
	return p.Voice.Engine
}

// inPersonsWords puts the person's own words (Settings → Voice) over what was recognized, as the live dictation does.
// Without settings to read, or without words, the text stays as heard.
func (s *Server) inPersonsWords(r *http.Request, text string) string {
	p, ok := s.personOf(r)
	if !ok || text == "" || len(p.Voice.Words) == 0 {
		return text
	}
	words := make([]dict.Entry, 0, len(p.Voice.Words))
	for _, w := range p.Voice.Words {
		words = append(words, dict.Entry{Word: w.Word, Heard: w.Heard})
	}
	return dict.Apply(text, dict.Clean(words))
}
