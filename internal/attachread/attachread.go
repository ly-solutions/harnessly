// Package attachread turns what a message carries besides its text into text: a voice or a round video into its
// speech, a video into a few frames and its sound, a photo into a description and all the text on it (OCR), a document
// (pdf, docx, xlsx, txt…) into its text, a link into the title and the gist of its page. Metis reads a chat as text:
// before this a voice was an empty message and a photo a guess.
//
// It runs where the files are — on the machine of the person — so the text never travels to the hub: the event carries
// only the fact that its content was read and the signals found in it (internal/dotsignal). The result is kept
// encrypted and apart for each owner (a key of its own per owner, a cache by the hash of the file), the spend is capped
// by a budget per owner per day, and a failure is not an error: the item is simply «not read» and goes on without text.
package attachread

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Kind is what an item is.
type Kind string

const (
	Voice    Kind = "voice"    // a voice message, an audio file of speech
	Video    Kind = "video"    // a video or a round video message
	Photo    Kind = "photo"    // a picture, a screenshot
	Document Kind = "document" // pdf, docx, xlsx, pptx, txt and alike
	Link     Kind = "link"     // the page behind a link
)

// Status of a result.
const (
	OK       = "ok"       // the content was read
	Unparsed = "unparsed" // it could not be read: the item goes on without text
	Skipped  = "skipped"  // it was left out on purpose: too large, a sticker, budget
)

// Item is one thing to understand.
type Item struct {
	// Owner is who the content belongs to (the connection): the cache and the budget are theirs alone.
	Owner string
	// Key names the item for the owner (a message: "tg:<chat>:<id>"), so that a reader finds the result without the file.
	Key  string
	Kind Kind
	// Name and Mime are the file's own; Path is the file on this machine, URL the link.
	Name, Mime string
	Path       string
	URL        string
	// Preview is what the source already says of a link (Telegram's preview: title and description): free text.
	Preview string
	// Caption is the text of the message the item came with: it helps the model, and is never repeated in the result.
	Caption string
	// Seconds is the length of a sound or a video when the source knows it; 0 when unknown.
	Seconds int
	// Size is the size the source knows before the file is fetched; 0 when unknown (the file's own size counts then).
	Size int64
	// Native reads speech with the source's own means (Telegram's transcription) before any paid model; nil when none.
	Native func(ctx context.Context) (string, error)
}

// Result is what was understood.
type Result struct {
	Status string `json:"status"`
	Kind   Kind   `json:"kind"`
	// Text is the content, as a few lines the agent reads: the speech, the description and the text of a picture, the
	// text of a document or its gist.
	Text string `json:"text,omitempty"`
	// Why says what stopped an unparsed or skipped item, in a few words.
	Why     string  `json:"why,omitempty"`
	Via     string  `json:"via,omitempty"` // the model or the tool that read it
	CostUSD float64 `json:"costUsd,omitempty"`
	Ms      int64   `json:"ms,omitempty"`
	Cached  bool    `json:"cached,omitempty"`
	At      int64   `json:"at,omitempty"`
}

// Limits of what is read; larger items are skipped, not cut.
const (
	MaxVoiceBytes = 25 << 20
	MaxVoiceSec   = 20 * 60
	MaxVideoBytes = 60 << 20
	MaxVideoSec   = 6 * 60
	MaxPhotoBytes = 12 << 20
	MaxDocBytes   = 25 << 20
	// MaxText is the longest content kept: a longer one is boiled down to its gist.
	MaxText = 6000
	// summaryFrom is the length of a text from which it is boiled down.
	summaryFrom = 4500
)

// Engine reads items. Safe for concurrent use.
type Engine struct {
	Dir string // where the cache and the budget live (<data>/attach)
	// Key gives the OpenRouter key (openrouter-key of the safe); nil: the environment's OPENROUTER_API_KEY.
	Key func(ctx context.Context) (string, error)
	// Models choose the models by task; the zero value is the default set.
	Models Models
	// DailyUSD is the most one owner's items may cost in a day; 0 is DefaultDailyUSD, negative is no spending at all
	// (only the free means: Telegram's transcription, local extraction).
	DailyUSD float64
	// Transcribe is a free recognition of speech that runs after the source's own and before the paid models (the
	// ChatGPT plan's): pcm is mono, 16 kHz, 16-bit little-endian. An error or an empty text falls through to the
	// models; nil is no such recognition.
	Transcribe func(ctx context.Context, pcm []byte) (string, error)
	// Parallel bounds the items read at once; 0 is 4.
	Parallel int
	Now      func() time.Time
	// API is the OpenRouter chat-completions address (a test's server); empty is the real one.
	API string

	once  sync.Once
	slots chan struct{}
	cache *cache
	bud   *budget
}

// DefaultDailyUSD is the day's budget for one owner: voices and photos cost fractions of a cent each.
const DefaultDailyUSD = 0.5

func (e *Engine) init() {
	e.once.Do(func() {
		n := e.Parallel
		if n <= 0 {
			n = 4
		}
		e.slots = make(chan struct{}, n)
		if e.Now == nil {
			e.Now = time.Now
		}
		e.cache = newCache(e.Dir, e.Now)
		e.bud = newBudget(e.Dir, e.Now)
	})
}

func (e *Engine) limitUSD() float64 {
	if e.DailyUSD == 0 {
		return DefaultDailyUSD
	}
	return e.DailyUSD
}

// Cached gives the result kept for an item of an owner, without any work: what a reader of a chat shows.
func (e *Engine) Cached(owner, key string) (Result, bool) {
	e.init()
	return e.cache.getKey(owner, key)
}

// Spent is what the owner's items cost today.
func (e *Engine) Spent(owner string) float64 {
	e.init()
	return e.bud.spent(owner)
}

// Understand reads one item. It never fails: what cannot be read is a Result with a status and a reason.
func (e *Engine) Understand(ctx context.Context, it Item) (res Result) {
	e.init()
	started := time.Now()
	defer func() {
		res.Kind, res.Ms, res.At = it.Kind, time.Since(started).Milliseconds(), e.Now().Unix()
		if it.Key != "" && it.Owner != "" && !res.Cached {
			e.cache.putKey(it.Owner, it.Key, res)
		}
	}()
	if it.Owner == "" {
		return Result{Status: Skipped, Why: "no owner"}
	}
	if why := it.Oversize(); why != "" {
		return Result{Status: Skipped, Why: why}
	}
	hash, err := it.fingerprint()
	if err != nil {
		return Result{Status: Unparsed, Why: "no file"}
	}
	if r, ok := e.cache.getHash(it.Owner, hash); ok {
		r.Cached = true
		if it.Key != "" {
			e.cache.putKey(it.Owner, it.Key, r)
		}
		return r
	}
	select {
	case e.slots <- struct{}{}:
		defer func() { <-e.slots }()
	case <-ctx.Done():
		return Result{Status: Unparsed, Why: "cancelled"}
	}
	run := &run{e: e, owner: it.Owner}
	var text, via string
	switch it.Kind {
	case Voice:
		text, via, err = run.voice(ctx, it)
	case Video:
		text, via, err = run.video(ctx, it)
	case Photo:
		text, via, err = run.photo(ctx, it)
	case Document:
		text, via, err = run.document(ctx, it)
	case Link:
		text, via, err = run.link(ctx, it)
	default:
		return Result{Status: Skipped, Why: "kind"}
	}
	res = Result{Via: via, CostUSD: run.cost}
	text = strings.TrimSpace(text)
	switch {
	case errors.Is(err, errBudget):
		res.Status, res.Why = Skipped, "daily budget"
	case err != nil:
		res.Status, res.Why = Unparsed, clip(err.Error(), 160)
	case text == "":
		res.Status, res.Why = Unparsed, "nothing in it"
	default:
		res.Status, res.Text = OK, text
	}
	if res.Status == OK || res.Status == Unparsed && res.Why == "nothing in it" {
		e.cache.putHash(it.Owner, hash, res)
	}
	return res
}

// errBudget is the day's budget being spent.
var errBudget = errors.New("daily budget is spent")

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
