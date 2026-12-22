package cloud

import (
	"context"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/voice/pcm"
)

// Dictation on the ChatGPT plan while the person speaks. The plan's way takes finished recordings only, so the speech is
// cut where the person pauses and every piece is recognized as a recording of its own: the words come a moment after
// they are said, not letter by letter.
//
// A piece of a few seconds is heard worse than a whole phrase and ends with a full stop of its own, so its words are
// provisional. Pieces make up a stretch of about half a minute, which is recognized once more as a whole when it ends (or
// at the stop); its text takes the place of its pieces' words. The audio is so sent twice, and no more than that. A short
// dictation is one stretch, recognized whole after the stop exactly as without the pieces; of a long one only the last
// stretch is left to wait for.
//
// What does not come through is kept and asked again: a dropped connection holds the audio and goes on from there; a
// reached limit, a refused sign-in or a closed address stop the pieces, the person is told while they still speak, and the
// recording is tried once more at the stop.

// The cutting, in frames of 30 ms.
const (
	liveFrame = 480 // samples
	frameLen  = 2 * liveFrame

	// pieceVoiced: less voice than this is a click or a breath, not a word to ask about.
	pieceVoiced = 6
	// piecePause ends a piece: 450 ms without a voice.
	piecePause = 15
	// pieceMax: somebody who does not pause gets a cut at the quietest moment of the piece's second half.
	pieceMax = 8000 / 30
	// lead is how much of the quiet before the next words goes with them, so their first sound is not cut off.
	lead = 6
	// clickQuiet: a sound too short for a word is let go after this long a quiet.
	clickQuiet = 1000 / 30
	// stretchMin: a pause ends the stretch from here on; stretchMax: any cut does.
	stretchMin = 20000 / 30
	stretchMax = 40000 / 30
	// idleQuiet ends a stretch of at least idleMin while the person thinks: its words are made exact meanwhile.
	idleQuiet = 2500 / 30
	idleMin   = 5000 / 30
	// mergeMax caps the pieces that waited (a slow or lost connection) and go in one request.
	mergeMax = 24000 / 30

	// voiceMin and voiceMax bound the loudness taken for a voice, voiceOver times the room's own noise; a frame under
	// soundMin is silence whoever listens (the machine's own engine asks nothing below it either).
	voiceMin  = 0.006
	voiceMax  = 0.05
	voiceOver = 3
	soundMin  = 0.002
)

// livePace is how long the pieces' requests wait; tests make it short.
type livePace struct {
	pieceWait, wholeWait time.Duration // for an answer
	retry, retryMax      time.Duration // after a lost connection, doubled with every failure
	limit, limitMax      time.Duration // after a reached limit, when the server names no time; limit also tops retries it answers
	limitBrief           time.Duration // a wait the server asked for that is no longer than this is not told
	// patience is how long after the stop the text is waited for; the page gives up at 65 s.
	patience time.Duration
	// tries is how many times a stretch is asked after the stop while the connection fails.
	tries int
}

var defaultPace = livePace{
	pieceWait: 20 * time.Second, wholeWait: 40 * time.Second,
	retry: time.Second, retryMax: 8 * time.Second,
	limit: time.Minute, limitMax: 5 * time.Minute, limitBrief: 10 * time.Second,
	patience: 50 * time.Second, tries: 3,
}

// What the person reads while they still speak and the words stopped coming.
var liveNotices = map[string]locale.Text{
	NoticeLimit: locale.T("The ChatGPT plan's recognition limit is reached. The recording goes on: it is tried again when you stop, and kept if that fails.",
		"Лимит распознавания по подписке ChatGPT исчерпан. Запись идёт: попробую ещё раз после остановки, а если не выйдет — сохраню её."),
	NoticeLogin: locale.T("ChatGPT did not accept this machine's sign-in. The recording goes on and will not be lost; sign in again after it.",
		"ChatGPT не принял вход этой машины. Запись идёт и не пропадёт; войдите заново после неё."),
	NoticeClosed: locale.T("ChatGPT refuses to recognize: this unofficial way may be closed. The recording goes on and will be kept; pick another model in Voice input.",
		"ChatGPT отказывает в распознавании: возможно, этот неофициальный способ закрыт. Запись идёт и сохранится; выберите другую модель в «Голосовом вводе»."),
	NoticeLost: locale.T("ChatGPT does not answer. The recording goes on; the words come when it is back.",
		"ChatGPT не отвечает. Запись идёт, слова появятся, когда связь вернётся."),
}

type pieceState int

const (
	pieceWaits pieceState = iota
	pieceAsked
	pieceSaid
)

// piece is a part of a stretch between two cuts.
type piece struct {
	from, to int // bytes of the stretch's audio
	soft     bool
	state    pieceState
	text     string
}

// stretch is a run of pieces that is recognized once more as a whole.
type stretch struct {
	audio  []byte
	pieces []*piece
	closed bool // no more audio comes into it
	soft   bool // it ended without a pause
	loose  bool // it has sound outside its pieces, too faint or short to be one
	asked  bool // the whole of it is being recognized
	exact  bool // text is of the whole of it
	given  bool // given up on after the stop
	tries  int
	text   string
}

func (s *stretch) settle(text string) {
	s.text, s.exact, s.asked, s.audio, s.pieces = text, true, false, nil, nil
}

// heard says the pieces have been recognized and hold everything there is to hear in the stretch.
func (s *stretch) heard() bool {
	for _, p := range s.pieces {
		if p.state != pieceSaid {
			return false
		}
	}
	return s.closed && !s.loose
}

func (s *stretch) said() string {
	if s.exact {
		return s.text
	}
	parts := make([]saidPart, 0, len(s.pieces))
	for _, p := range s.pieces {
		if p.state == pieceSaid {
			parts = append(parts, saidPart{p.text, p.soft})
		}
	}
	return joinSaid(parts)
}

// lane is one request at a time: the pieces have theirs and the whole stretches theirs, so a long stretch being made
// exact does not hold up the words being said.
type lane struct {
	busy  bool
	fails int
	next  time.Time
}

type liveAnswer struct {
	s       *stretch
	p       *piece // nil: the whole stretch
	text    string
	failure *planFailure
	opts    Options
}

type liveDictation struct {
	ctx  context.Context
	opts Options
	ev   Events
	pace livePace

	stretches []*stretch
	from      int // where the piece being said begins in the last stretch
	at        int // how far it has been listened to
	voiced    int
	quiet     int
	floor     float64 // the room's own noise

	stopped  bool
	deadline time.Time
	refused  bool // the plan does not take this at all: nothing is asked until the stop
	limits   int  // refusals for the limit in a row
	pieces   lane
	wholes   lane
	answers  chan liveAnswer
	last     *planFailure
	told     map[string]bool
	shown    string
}

func chatGPTLive(ctx context.Context, opts Options, audio <-chan []byte, ev Events) {
	runLive(ctx, opts, audio, ev, defaultPace)
}

func runLive(ctx context.Context, opts Options, audio <-chan []byte, ev Events, pace livePace) {
	// What is still being asked when the text is ready, or when the person cancelled, is dropped.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	l := &liveDictation{ctx: ctx, opts: opts, ev: ev, pace: pace, stretches: []*stretch{{}}, floor: soundMin,
		answers: make(chan liveAnswer), told: map[string]bool{}}
	ev.Ready()
	for {
		l.ask()
		if l.over() {
			l.finish()
			return
		}
		select {
		case <-ctx.Done():
			return
		case b, ok := <-audio:
			if !ok {
				if ctx.Err() != nil {
					return
				}
				audio = nil
				l.stop()
				break
			}
			if l.hear(b); l.held() > chatGPTHoldMax {
				ev.Fail("", msgPlanTooLong.String())
				return
			}
		case a := <-l.answers:
			l.take(a)
		case <-l.wake():
		}
	}
}

// --- listening: where the speech is cut ------------------------------------------------------------------------------

func (l *liveDictation) open() *stretch { return l.stretches[len(l.stretches)-1] }

func (l *liveDictation) held() int {
	n := 0
	for _, s := range l.stretches {
		n += len(s.audio)
	}
	return n
}

func (l *liveDictation) hear(b []byte) {
	s := l.open()
	s.audio = append(s.audio, b...)
	for l.at+frameLen <= len(l.open().audio) {
		l.frame()
	}
}

// loudness is the audio's level, 0 to 1.
func loudness(b []byte) float64 {
	if len(b) < 2 {
		return 0
	}
	return math.Sqrt(pcm.Energy(b)/float64(len(b)/2)) / 32768
}

// sounds says there may be something to hear in the audio.
func sounds(b []byte) bool {
	for i := 0; i < len(b); i += frameLen {
		if loudness(b[i:min(i+frameLen, len(b))]) >= soundMin {
			return true
		}
	}
	return false
}

// frame listens to the next 30 ms and cuts the speech when it is time to.
func (l *liveDictation) frame() {
	s := l.open()
	level := loudness(s.audio[l.at : l.at+frameLen])
	l.at += frameLen
	if level >= min(max(l.floor*voiceOver, voiceMin), voiceMax) {
		l.voiced++
		l.quiet = 0
	} else {
		l.quiet++
	}
	// The noise is what the quietest moments are like: followed down at once, up slowly (twofold in some four seconds).
	if level < l.floor {
		l.floor = level
	} else {
		l.floor = max(l.floor, soundMin/voiceOver) * 1.005
	}

	switch word := l.voiced >= pieceVoiced; {
	case word && l.quiet >= piecePause:
		l.cut(l.at-lead*frameLen, false)
	case word && l.at-l.from >= pieceMax*frameLen:
		to := pcm.Quietest(s.audio, (l.from+pieceMax/2*frameLen)/2, l.at/2, liveFrame)
		l.cut(2*to, true)
	case word:
	case l.voiced > 0 && l.quiet >= clickQuiet:
		l.voiced = 0
		l.pass()
	case l.voiced == 0:
		l.pass()
		if at := l.at - lead*frameLen; l.at >= stretchMax*frameLen ||
			len(s.pieces) > 0 && l.quiet >= idleQuiet && l.at >= idleMin*frameLen {
			l.close(at, false)
		}
	}
}

// pass moves the beginning of the next piece along the quiet, leaving a little of it before the words to come.
func (l *liveDictation) pass() {
	s := l.open()
	for to := l.at - lead*frameLen; l.from+frameLen <= to; l.from += frameLen {
		s.loose = s.loose || sounds(s.audio[l.from:l.from+frameLen])
	}
	// Silence before the first words of a stretch is not kept.
	if len(s.pieces) == 0 && !s.loose && l.from > 0 {
		s.audio = s.audio[l.from:]
		l.at -= l.from
		l.from = 0
	}
}

// cut ends the piece being said at `to`; soft: no pause was there.
func (l *liveDictation) cut(to int, soft bool) {
	s := l.open()
	s.pieces = append(s.pieces, &piece{from: l.from, to: to, soft: soft})
	l.begin(to)
	if to >= stretchMax*frameLen || !soft && to >= stretchMin*frameLen {
		l.close(to, soft)
	}
}

// close ends the stretch at `at` and opens the next one with what is after it.
func (l *liveDictation) close(at int, soft bool) {
	s := l.open()
	rest := append([]byte(nil), s.audio[at:]...)
	s.loose = s.loose || sounds(s.audio[min(l.from, at):at])
	s.audio, s.closed, s.soft = s.audio[:at:at], true, soft
	l.stretches = append(l.stretches, &stretch{audio: rest})
	l.begin(0)
}

// begin starts listening for a piece at a place of the last stretch.
func (l *liveDictation) begin(at int) { l.from, l.at, l.voiced, l.quiet = at, at, 0, 0 }

// stop: no more audio. What waited for a better moment is asked now.
func (l *liveDictation) stop() {
	s := l.open()
	s.loose = s.loose || sounds(s.audio[l.from:])
	s.closed, l.stopped = true, true
	l.deadline = time.Now().Add(l.pace.patience)
	l.wholes.next, l.wholes.fails = time.Time{}, 0
}

// --- asking ----------------------------------------------------------------------------------------------------------

// ask sends what is due: a stretch that ended, and the words said last.
func (l *liveDictation) ask() {
	now := time.Now()
	if !l.wholes.busy {
		l.askWhole(now)
	}
	if !l.pieces.busy && !l.stopped && !l.refused && !now.Before(l.pieces.next) {
		l.askPiece()
	}
}

func (l *liveDictation) askWhole(now time.Time) {
	for _, s := range l.stretches {
		if !s.closed || s.exact || s.given {
			continue
		}
		if len(s.pieces) == 0 && !s.loose {
			s.settle("") // silence is not sent
			continue
		}
		// One piece that is all there is to hear: it has been asked already, or is being.
		if len(s.pieces) == 1 && !s.loose {
			if only := s.pieces[0]; only.state == pieceSaid {
				s.settle(only.text)
				continue
			} else if only.state == pieceAsked {
				continue
			}
		}
		if now.Before(l.wholes.next) || l.refused && !l.stopped {
			return
		}
		s.asked, l.wholes.busy = true, true
		l.send(s, nil, s.audio, l.pace.wholeWait)
		return
	}
}

func (l *liveDictation) askPiece() {
	for _, s := range l.stretches {
		if s.exact || s.asked {
			continue
		}
		for i, p := range s.pieces {
			if p.state != pieceWaits {
				continue
			}
			// Those that waited meanwhile go with it: fewer requests, and words heard in their context.
			j := i + 1
			for j < len(s.pieces) && s.pieces[j].state == pieceWaits && s.pieces[j].to-p.from <= mergeMax*frameLen {
				j++
			}
			p.to, p.soft = s.pieces[j-1].to, s.pieces[j-1].soft
			s.pieces = append(s.pieces[:i+1], s.pieces[j:]...)
			p.state, l.pieces.busy = pieceAsked, true
			l.send(s, p, s.audio[p.from:p.to], l.pace.pieceWait)
			return
		}
	}
}

func (l *liveDictation) send(s *stretch, p *piece, audio []byte, wait time.Duration) {
	opts := l.opts
	go func() {
		text, failure := chatGPTTranscribe(l.ctx, &opts, audio, wait)
		select {
		case l.answers <- liveAnswer{s: s, p: p, text: text, failure: failure, opts: opts}:
		case <-l.ctx.Done():
		}
	}()
}

func (l *liveDictation) take(a liveAnswer) {
	ln := &l.pieces
	if a.p == nil {
		ln = &l.wholes
		a.s.asked = false
	}
	ln.busy = false
	if a.failure != nil {
		if a.p != nil {
			a.p.state = pieceWaits
		}
		l.failed(a, ln)
		return
	}
	// The sign-in may have been read again on the way.
	l.opts.Key, l.opts.Folder = a.opts.Key, a.opts.Folder
	ln.fails, l.limits = 0, 0
	switch {
	case a.p == nil:
		a.s.settle(a.text)
	case a.s.exact: // late: the whole stretch has been heard since
		return
	default:
		a.p.state, a.p.text = pieceSaid, a.text
	}
	l.show()
}

func (l *liveDictation) failed(a liveAnswer, ln *lane) {
	f := a.failure
	l.last = f
	now := time.Now()
	switch f.code {
	case NoticeLost:
		// A server that takes the audio and fails is asked ever more rarely; a dead connection costs nothing to try.
		top := l.pace.retryMax
		if f.answered {
			top = max(top, l.pace.limit)
		}
		ln.next = now.Add(min(l.pace.retry<<min(ln.fails, 10), top))
		ln.fails++
		// One request that did not come through is made up for by the next; the person is told of an outage.
		if ln.fails > 1 {
			l.tell(f.code)
		}
		if l.stopped && a.p == nil {
			a.s.tries++
			a.s.given = a.s.tries >= l.pace.tries
		}
		return
	case NoticeLimit:
		wait := f.after // the server's own time is kept to, however long
		if wait == 0 {
			wait = min(l.pace.limit<<min(l.limits, 10), l.pace.limitMax)
		}
		l.limits++
		l.pieces.next, l.wholes.next = now.Add(wait), now.Add(wait)
		// Asked to wait a moment, it waits a moment; that is no limit to tell about, unless it comes again.
		if f.after > 0 && f.after <= l.pace.limitBrief && l.limits < l.pace.tries && (!l.stopped || now.Add(wait).Before(l.deadline)) {
			return
		}
	default:
		l.refused = true
	}
	l.tell(f.code)
	// The answer after the stop is the last word: the rest is not asked to hear the same.
	if l.stopped && a.p == nil {
		for _, s := range l.stretches {
			s.given = s.given || !s.exact
		}
	} else if l.stopped {
		l.wholes.next = time.Time{}
	}
}

func (l *liveDictation) tell(code string) {
	if l.stopped || l.told[code] || l.ev.Notice == nil {
		return
	}
	l.told[code] = true
	l.ev.Notice(code, liveNotices[code].String())
}

// --- the text --------------------------------------------------------------------------------------------------------

func (l *liveDictation) text() string {
	parts := make([]saidPart, 0, len(l.stretches))
	for _, s := range l.stretches {
		parts = append(parts, saidPart{s.said(), s.soft})
	}
	return joinSaid(parts)
}

func (l *liveDictation) show() {
	if t := l.text(); t != l.shown {
		l.shown = t
		l.ev.Partial(t)
	}
}

// over says there is nothing more to wait for.
func (l *liveDictation) over() bool {
	if !l.stopped {
		return false
	}
	if !time.Now().Before(l.deadline) {
		return true
	}
	for _, s := range l.stretches {
		if !s.exact && !s.given {
			return false
		}
	}
	return true
}

// finish gives the text: of the whole stretches, and of the pieces where a whole one did not come through but its pieces
// had everything. With something never heard the recording is the person's to try again.
func (l *liveDictation) finish() {
	for _, s := range l.stretches {
		if s.exact || s.heard() {
			continue
		}
		code, message := NoticeLost, msgPlanLate.String()
		if l.last != nil {
			code, message = l.last.code, l.last.message
		}
		l.ev.Fail(code, message)
		return
	}
	l.ev.Final(l.text())
}

// wake fires when a request put off is due, or the wait for the text is over.
func (l *liveDictation) wake() <-chan time.Time {
	now := time.Now()
	var at time.Time
	soon := func(t time.Time) {
		if t.After(now) && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	if !l.wholes.busy {
		soon(l.wholes.next)
	}
	if !l.pieces.busy && !l.stopped {
		soon(l.pieces.next)
	}
	if l.stopped {
		soon(l.deadline)
	}
	if at.IsZero() {
		return nil
	}
	return time.After(at.Sub(now))
}

// saidPart is the text of a part of the speech; soft: no pause was where it ends, so its sentence goes on.
type saidPart struct {
	text string
	soft bool
}

// joinSaid puts the parts together. Every part was heard as a recording of its own, so it begins with a capital letter
// and ends with a full stop even where the person only drew no breath: at such a cut the two are taken back.
func joinSaid(parts []saidPart) string {
	var b strings.Builder
	soft := false
	for _, p := range parts {
		t := strings.TrimSpace(p.text)
		if t == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		if soft {
			t = lowerFirst(t)
		}
		soft = p.soft && !strings.HasSuffix(t, "?") && !strings.HasSuffix(t, "!")
		if soft {
			t = strings.TrimRight(t, ".…")
		}
		b.WriteString(t)
	}
	return strings.TrimSpace(b.String())
}

// lowerFirst takes back a sentence's capital letter; «I», «API» and «Я» stay as they are.
func lowerFirst(t string) string {
	first, n := utf8.DecodeRuneInString(t)
	second, _ := utf8.DecodeRuneInString(t[n:])
	if !unicode.IsUpper(first) || !unicode.IsLower(second) {
		return t
	}
	return string(unicode.ToLower(first)) + t[n:]
}
