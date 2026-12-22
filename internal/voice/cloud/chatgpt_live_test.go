package cloud

import (
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The fake server hears what the tests say: a word is samples of one value, and the value is its number in fakeWords.
var fakeWords = []string{"ноль", "привет", "это", "живая", "диктовка", "и", "ещё", "одна", "фраза", "stop"}

const wordLevel = 3000

func quietMS(ms int) []byte { return make([]byte, ms*16*2) }

func wordMS(i, ms int) []byte {
	b := make([]byte, 0, ms*16*2)
	for range ms * 16 {
		b = binary.LittleEndian.AppendUint16(b, uint16(wordLevel+100*i))
	}
	return b
}

// say is words of 300 ms with 60 ms between them and a pause of 600 ms after.
func say(words ...int) []byte {
	var b []byte
	for _, w := range words {
		b = append(append(b, wordMS(w, 300)...), quietMS(60)...)
	}
	return append(b, quietMS(600)...)
}

// heardIn is the words of a WAV, as the fake server writes them down: a sentence with a capital letter and a full stop.
func heardIn(wav []byte) string {
	var out []string
	last := 0
	for i := 44; i+1 < len(wav); i += 2 {
		v := int(int16(binary.LittleEndian.Uint16(wav[i:])))
		if v != 0 && v != last {
			out = append(out, fakeWords[(v-wordLevel)/100])
		}
		last = v
	}
	if len(out) == 0 {
		return ""
	}
	t := strings.Join(out, " ")
	return strings.ToUpper(t[:2]) + t[2:] + "."
}

// fakePlan is the plan's endpoint: it keeps what it was asked, and answer may refuse the n-th request (from 1).
type fakePlan struct {
	mu     sync.Mutex
	asked  []string // the texts of the recordings, in the order they came
	secs   float64
	tokens []string
	answer func(n int, text string, w http.ResponseWriter, r *http.Request) bool // true: answered
}

func (f *fakePlan) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	file, _, err := r.FormFile("file")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	wav, _ := io.ReadAll(file)
	text := heardIn(wav)
	f.mu.Lock()
	f.asked = append(f.asked, text)
	f.secs += float64(len(wav)-44) / 32000
	f.tokens = append(f.tokens, r.Header.Get("Authorization"))
	n := len(f.asked)
	f.mu.Unlock()
	if f.answer != nil && f.answer(n, text, w, r) {
		return
	}
	_, _ = w.Write([]byte(`{"text":` + strconv.Quote(text) + `}`))
}

func (f *fakePlan) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

type liveRun struct {
	t        *testing.T
	pcm      chan []byte
	done     chan struct{}
	cancel   context.CancelFunc
	mu       sync.Mutex
	partials []string
	notices  []string
	final    *string
	why      string
	failure  string
}

var testPace = livePace{
	pieceWait: 2 * time.Second, wholeWait: 2 * time.Second,
	retry: 5 * time.Millisecond, retryMax: 20 * time.Millisecond,
	limit: time.Hour, limitMax: time.Hour, limitBrief: 2 * time.Second,
	patience: 3 * time.Second, tries: 3,
}

func startLive(t *testing.T, h http.Handler, opts Options, pace livePace) *liveRun {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	opts.Endpoint = srv.URL
	if opts.Key == "" {
		opts.Key = "tok"
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	r := &liveRun{t: t, pcm: make(chan []byte), done: make(chan struct{}), cancel: cancel}
	keep := func(f func()) { r.mu.Lock(); defer r.mu.Unlock(); f() }
	go func() {
		defer close(r.done)
		runLive(ctx, opts, r.pcm, Events{
			Ready:   func() {},
			Partial: func(s string) { keep(func() { r.partials = append(r.partials, s) }) },
			Final:   func(s string) { keep(func() { r.final = &s }) },
			Fail:    func(why, m string) { keep(func() { r.why, r.failure = why, m }) },
			Notice:  func(code, m string) { keep(func() { r.notices = append(r.notices, code) }) },
		}, pace)
	}()
	return r
}

// feed gives the audio in the recorder's chunks of 250 ms.
func (r *liveRun) feed(b []byte) {
	for len(b) > 0 {
		n := min(8000, len(b))
		r.pcm <- b[:n]
		b = b[n:]
	}
}

func (r *liveRun) shown() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.partials) == 0 {
		return ""
	}
	return r.partials[len(r.partials)-1]
}

func (r *liveRun) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(2 * time.Millisecond) {
		if ok() {
			return
		}
	}
	r.t.Fatalf("never: %s (shown %q, notices %q, failure %q)", what, r.shown(), r.notices, r.failure)
}

func (r *liveRun) stop() {
	r.t.Helper()
	close(r.pcm)
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		r.t.Fatal("no end after the stop")
	}
}

func (r *liveRun) wantFinal(want string) {
	r.t.Helper()
	if r.final == nil || *r.final != want || r.failure != "" {
		got := "none"
		if r.final != nil {
			got = *r.final
		}
		r.t.Fatalf("final %q, failure %q; want %q", got, r.failure, want)
	}
}

// The words come at the pauses, before the stop; the final text is the whole recording's own, with its punctuation.
func TestLiveWordsComeAtPauses(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{Lang: "ru"}, testPace)
	r.feed(say(1))
	r.until("the first piece", func() bool { return r.shown() == "Привет." })
	r.feed(say(2, 3, 4))
	r.until("the second piece", func() bool { return r.shown() == "Привет. Это живая диктовка." })
	r.stop()
	r.wantFinal("Привет это живая диктовка.")
	if got := plan.requests(); !slices.Equal(got, []string{"Привет.", "Это живая диктовка.", "Привет это живая диктовка."}) {
		t.Fatalf("requests: %q", got)
	}
}

// One phrase is one recording: it is not sent a second time for the final text.
func TestLiveOnePhraseIsAskedOnce(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(append(quietMS(2000), say(1, 2)...))
	r.until("the words", func() bool { return r.shown() != "" })
	r.stop()
	r.wantFinal("Привет это.")
	if got := plan.requests(); len(got) != 1 {
		t.Fatalf("requests: %q", got)
	}
}

// Somebody who does not pause sees words too: the cut falls between words, and the sentence is not broken there.
func TestLiveWithoutPauses(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	var speech []byte
	for i := range 30 { // 10.8 s
		speech = append(append(speech, wordMS(1+i%8, 300)...), quietMS(60)...)
	}
	r.feed(speech)
	r.until("the words", func() bool { return r.shown() != "" })
	first := r.shown()
	if strings.HasSuffix(first, ".") || len(strings.Fields(first)) < 10 {
		t.Fatalf("the first piece: %q", first)
	}
	r.stop()
	if r.final == nil || len(strings.Fields(*r.final)) != 30 || strings.Count(*r.final, ".") != 1 {
		t.Fatalf("final: %v", r.final)
	}
}

// Silence is sent nowhere.
func TestLiveSilence(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(quietMS(50_000))
	r.stop()
	r.wantFinal("")
	if got := plan.requests(); len(got) != 0 {
		t.Fatalf("requests: %q", got)
	}
}

// A long dictation is made exact stretch by stretch while it goes on, so only its end is waited for; no audio is sent
// more than twice.
func TestLiveLongDictation(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	want := 0
	for range 40 { // 40 phrases of 2 s
		r.feed(say(1, 2, 3, 4))
		want += 4
		time.Sleep(3 * time.Millisecond)
	}
	r.until("an exact stretch", func() bool {
		return slices.ContainsFunc(plan.requests(), func(s string) bool { return len(strings.Fields(s)) >= 36 })
	})
	r.stop()
	if r.final == nil || len(strings.Fields(*r.final)) != want {
		t.Fatalf("final: %v, failure %q", r.final, r.failure)
	}
	if spoken := 40 * 2.04; plan.secs > 2*spoken+1 {
		t.Fatalf("%.0f s sent for %.0f s spoken", plan.secs, spoken)
	}
}

// While the person thinks, what they said is made exact.
func TestLiveIdle(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(say(1, 2))
	r.feed(say(3, 4))
	r.feed(quietMS(5000))
	r.until("the exact words", func() bool { return r.shown() == "Привет это живая диктовка." })
	r.feed(say(6))
	r.stop()
	r.wantFinal("Привет это живая диктовка. Ещё.")
}

// A stream that drops in the middle keeps the words it had, goes on when the connection is back, and loses none.
func TestLiveDroppedConnection(t *testing.T) {
	var down sync.Map
	plan := &fakePlan{answer: func(n int, _ string, w http.ResponseWriter, r *http.Request) bool {
		if _, is := down.Load("down"); !is {
			return false
		}
		conn, _, _ := w.(http.Hijacker).Hijack()
		_ = conn.Close()
		return true
	}}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(say(1))
	r.until("the first piece", func() bool { return r.shown() == "Привет." })
	down.Store("down", true)
	r.feed(say(2))
	r.feed(say(3))
	r.until("the notice", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.notices) == 1 })
	if r.shown() != "Привет." || r.notices[0] != NoticeLost {
		t.Fatalf("shown %q, notices %q", r.shown(), r.notices)
	}
	down.Delete("down")
	r.until("the words said meanwhile", func() bool { return strings.Contains(strings.ToLower(r.shown()), "живая") })
	if !strings.HasPrefix(r.shown(), "Привет. Это") {
		t.Fatalf("shown %q", r.shown())
	}
	r.stop()
	r.wantFinal("Привет это живая.")
	if len(r.notices) != 1 {
		t.Fatalf("notices: %q", r.notices)
	}
}

// The connection goes for good at the stop: the pieces had everything, so their words are the text.
func TestLiveFinalFromPieces(t *testing.T) {
	plan := &fakePlan{answer: func(_ int, text string, w http.ResponseWriter, _ *http.Request) bool {
		if len(strings.Fields(text)) < 3 {
			return false
		}
		w.WriteHeader(http.StatusBadGateway)
		return true
	}}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(say(1, 2))
	r.feed(say(3, 4))
	r.until("both pieces", func() bool { return r.shown() == "Привет это. Живая диктовка." })
	r.stop()
	r.wantFinal("Привет это. Живая диктовка.")
	if n := len(plan.requests()); n != 2+testPace.tries {
		t.Fatalf("%d requests", n)
	}
}

// A piece whose answer comes after the whole stretch was heard changes nothing.
func TestLiveLatePartial(t *testing.T) {
	hold, whole := make(chan struct{}), make(chan struct{})
	plan := &fakePlan{answer: func(_ int, text string, w http.ResponseWriter, _ *http.Request) bool {
		switch text {
		case "Живая.": // late
			<-hold
			_, _ = w.Write([]byte(`{"text":"поздно"}`))
			return true
		case "Привет это живая.":
			defer close(whole)
		}
		return false
	}}
	r := startLive(t, plan, Options{}, testPace)
	defer func() { r.cancel() }()
	r.feed(say(1, 2))
	r.until("the first piece", func() bool { return r.shown() == "Привет это." })
	r.feed(say(3))
	r.until("the second is asked", func() bool { return len(plan.requests()) == 2 })
	r.feed(quietMS(5000)) // the stretch ends
	<-whole
	r.until("the exact words", func() bool { return r.shown() == "Привет это живая." })
	close(hold)
	r.feed(say(8))
	r.until("the next words", func() bool { return r.shown() == "Привет это живая. Фраза." })
	r.stop()
	r.wantFinal("Привет это живая. Фраза.")
	for _, p := range r.partials {
		if strings.Contains(p, "поздно") {
			t.Fatalf("partials: %q", r.partials)
		}
	}
}

// At the plan's limit the person is told while they speak and nothing more is asked until the stop; what was heard was
// shown, and the failure says why the rest is not there.
func TestLiveLimit(t *testing.T) {
	plan := &fakePlan{answer: func(n int, _ string, w http.ResponseWriter, _ *http.Request) bool {
		if n == 1 {
			return false
		}
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(say(1))
	r.until("the first piece", func() bool { return r.shown() == "Привет." })
	r.feed(say(2))
	r.until("the notice", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.notices) == 1 })
	r.feed(say(3))
	r.feed(say(4))
	r.stop()
	if r.final != nil || !strings.Contains(r.failure, "limit") || !slices.Equal(r.notices, []string{NoticeLimit}) || r.shown() != "Привет." {
		t.Fatalf("final %v, failure %q, notices %q, shown %q", r.final, r.failure, r.notices, r.shown())
	}
	if got := plan.requests(); len(got) != 3 {
		t.Fatalf("a refused plan was asked on: %q", got)
	}
}

// A wait of a second that the server asks for is waited out, and nobody is told of a limit.
func TestLiveRetryAfter(t *testing.T) {
	plan := &fakePlan{answer: func(n int, _ string, w http.ResponseWriter, _ *http.Request) bool {
		if n != 1 {
			return false
		}
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}}
	r := startLive(t, plan, Options{}, testPace)
	began := time.Now()
	r.feed(say(1))
	r.until("the words", func() bool { return r.shown() == "Привет." })
	if took := time.Since(began); took < time.Second {
		t.Fatalf("asked again after %v", took)
	}
	r.stop()
	r.wantFinal("Привет.")
	if len(r.notices) != 0 {
		t.Fatalf("notices: %q", r.notices)
	}
}

// A long wait the server names is kept to, also when it is longer than the pieces' own longest one.
func TestLiveLongRetryAfter(t *testing.T) {
	plan := &fakePlan{answer: func(_ int, _ string, w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Retry-After", "3600")
		w.WriteHeader(http.StatusTooManyRequests)
		return true
	}}
	pace := testPace
	pace.limit, pace.limitMax = time.Millisecond, time.Millisecond
	r := startLive(t, plan, Options{}, pace)
	r.feed(say(1))
	r.until("the notice", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.notices) == 1 })
	r.feed(say(2))
	time.Sleep(50 * time.Millisecond)
	if got := plan.requests(); len(got) != 1 {
		t.Fatalf("asked before the time the server named: %q", got)
	}
	r.stop()
	if r.final != nil || len(plan.requests()) != 2 {
		t.Fatalf("final %v, requests %q", r.final, plan.requests())
	}
}

// A request the server refuses as such is not sent again and again, and is not called a lost connection.
func TestLiveRefusedRequest(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusBadRequest, http.StatusRequestEntityTooLarge} {
		plan := &fakePlan{answer: func(_ int, _ string, w http.ResponseWriter, _ *http.Request) bool {
			w.WriteHeader(status)
			return true
		}}
		r := startLive(t, plan, Options{}, testPace)
		r.feed(say(1))
		r.until("the notice", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.notices) == 1 })
		r.feed(say(2))
		time.Sleep(50 * time.Millisecond)
		if got := plan.requests(); len(got) != 1 || r.notices[0] != NoticeClosed {
			t.Fatalf("%d: requests %q, notices %q", status, got, r.notices)
		}
		r.stop()
		if r.final != nil || !strings.Contains(r.failure, strconv.Itoa(status)) || len(plan.requests()) != 2 {
			t.Fatalf("%d: final %v, failure %q, requests %q", status, r.final, r.failure, plan.requests())
		}
	}
}

// A sign-in the Codex CLI renewed meanwhile is read again; one that is refused for good is told of, without the token.
func TestLiveSignIn(t *testing.T) {
	refuse := func(token string) func(int, string, http.ResponseWriter, *http.Request) bool {
		return func(_ int, _ string, w http.ResponseWriter, r *http.Request) bool {
			if r.Header.Get("Authorization") != "Bearer "+token {
				return false
			}
			w.WriteHeader(http.StatusUnauthorized)
			return true
		}
	}
	plan := &fakePlan{answer: refuse("old")}
	r := startLive(t, plan, Options{Key: "old", Again: func() (string, string, error) { return "new", "acc", nil }}, testPace)
	r.feed(say(1))
	r.until("the words", func() bool { return r.shown() == "Привет." })
	r.feed(say(2))
	r.stop()
	r.wantFinal("Привет это.")
	if slices.Contains(plan.tokens[1:], "Bearer old") {
		t.Fatalf("the refused token was used again: %d requests", len(plan.tokens))
	}

	plan = &fakePlan{answer: refuse("secret-token")}
	r = startLive(t, plan, Options{Key: "secret-token", Again: func() (string, string, error) { return "secret-token", "", nil }}, testPace)
	r.feed(say(1))
	r.until("the notice", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return len(r.notices) == 1 })
	r.stop()
	if r.final != nil || r.why != NoticeLogin || !strings.Contains(r.failure, "Sign in again") || strings.Contains(r.failure, "secret") || r.notices[0] != NoticeLogin {
		t.Fatalf("final %v, failure %q, notices %q", r.final, r.failure, r.notices)
	}
}

// A cancelled dictation asks nothing more and says nothing.
func TestLiveCancel(t *testing.T) {
	plan := &fakePlan{}
	r := startLive(t, plan, Options{}, testPace)
	r.feed(say(1))
	r.until("the first piece", func() bool { return r.shown() != "" })
	r.feed(wordMS(2, 300))
	r.cancel()
	<-r.done
	if r.final != nil || r.failure != "" || len(plan.requests()) != 1 {
		t.Fatalf("final %v, failure %q, requests %q", r.final, r.failure, plan.requests())
	}
}

func TestJoinSaid(t *testing.T) {
	for _, c := range []struct {
		parts []saidPart
		want  string
	}{
		{[]saidPart{{"Hello there.", false}, {"How are you?", false}}, "Hello there. How are you?"},
		{[]saidPart{{"Открой файл.", true}, {"Который я просил.", false}}, "Открой файл который я просил."},
		{[]saidPart{{"Call the…", true}, {"API now.", false}}, "Call the API now."},
		{[]saidPart{{"So then.", true}, {"I left.", false}}, "So then I left."},
		{[]saidPart{{"Why?", true}, {"", false}, {"Because.", false}}, "Why? Because."},
		{nil, ""},
	} {
		if got := joinSaid(c.parts); got != c.want {
			t.Errorf("%v: %q, want %q", c.parts, got, c.want)
		}
	}
}
