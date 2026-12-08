package attachread

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fake is an OpenRouter that answers by what the call holds.
type fake struct {
	srv   *httptest.Server
	calls atomic.Int32
	cost  float64
	fail  map[string]bool // models that answer 500
}

func newFake(t *testing.T) *fake {
	f := &fake{cost: 0.001, fail: map[string]bool{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		var req struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if f.fail[req.Model] {
			http.Error(w, `{"error":{"message":"down"}}`, http.StatusInternalServerError)
			return
		}
		var all []string
		for _, m := range req.Messages {
			all = append(all, string(m.Content))
		}
		body := strings.Join(all, "\n")
		answer := "ответ " + req.Model
		switch {
		case strings.Contains(body, "input_audio"):
			answer = "Сдай отчёт до пятницы 12 декабря"
		case strings.Contains(body, "image_url"):
			answer = "Описание: скриншот.\nТекст: Дедлайн 15.12 в 18:00"
		case strings.Contains(body, "Сожми текст"):
			answer = "краткая суть"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}},
			"usage": map[string]float64{"cost": f.cost}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func engineFor(t *testing.T, f *fake) *Engine {
	return &Engine{Dir: t.TempDir(), API: f.srv.URL, Key: func(context.Context) (string, error) { return "k", nil }}
}

func write(t *testing.T, name string, b []byte) string {
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func zipOf(t *testing.T, name string, files map[string]string) string {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(c))
	}
	_ = zw.Close()
	return write(t, name, buf.Bytes())
}

func TestPhotoReadsTextAndCaches(t *testing.T) {
	f := newFake(t)
	e := engineFor(t, f)
	path := write(t, "shot.png", []byte("\x89PNG....fake"))
	it := Item{Owner: "tg:1", Key: "tg:5:9:media", Kind: Photo, Path: path, Mime: "image/png"}
	r := e.Understand(context.Background(), it)
	if r.Status != OK || !strings.Contains(r.Text, "15.12 в 18:00") || r.CostUSD == 0 {
		t.Fatalf("photo: %+v", r)
	}
	again := e.Understand(context.Background(), it)
	if !again.Cached || f.calls.Load() != 1 {
		t.Fatalf("the same file is read once: %+v calls=%d", again, f.calls.Load())
	}
	if got, ok := e.Cached("tg:1", "tg:5:9:media"); !ok || got.Text != r.Text {
		t.Fatalf("cached by key: %+v %v", got, ok)
	}
	if _, ok := e.Cached("tg:2", "tg:5:9:media"); ok {
		t.Fatal("another owner must not see it")
	}
}

func TestCacheIsEncryptedAndApartPerOwner(t *testing.T) {
	f := newFake(t)
	e := engineFor(t, f)
	path := write(t, "a.png", []byte("\x89PNG....x"))
	e.Understand(context.Background(), Item{Owner: "tg:1", Key: "k1", Kind: Photo, Path: path})
	var files int
	_ = filepath.Walk(e.Dir, func(p string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return nil
		}
		files++
		b, _ := os.ReadFile(p)
		if bytes.Contains(b, []byte("Дедлайн")) || bytes.Contains(b, []byte("tg:1")) {
			t.Errorf("%s holds the content or the owner in the clear", p)
		}
		return nil
	})
	if files < 3 {
		t.Fatalf("expected master key, budget and entries, got %d files", files)
	}
	// The same file for another owner is read again: nothing is shared.
	before := f.calls.Load()
	e.Understand(context.Background(), Item{Owner: "tg:2", Key: "k1", Kind: Photo, Path: path})
	if f.calls.Load() != before+1 {
		t.Fatal("another owner's cache must not answer")
	}
}

func TestVoiceNativeFirstThenModel(t *testing.T) {
	f := newFake(t)
	e := engineFor(t, f)
	path := write(t, "v.oga", bytes.Repeat([]byte("x"), 2000))
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Voice, Path: path,
		Native: func(context.Context) (string, error) { return "привет из телеграма", nil }})
	if r.Status != OK || r.Via != "native" || f.calls.Load() != 0 || r.CostUSD != 0 {
		t.Fatalf("native: %+v calls=%d", r, f.calls.Load())
	}
	path2 := write(t, "v2.oga", bytes.Repeat([]byte("y"), 2000))
	r = e.Understand(context.Background(), Item{Owner: "o", Kind: Voice, Path: path2,
		Native: func(context.Context) (string, error) { return "", fmt.Errorf("PREMIUM_ACCOUNT_REQUIRED") }})
	if r.Status != OK && !strings.Contains(r.Why, "sound") {
		t.Fatalf("model fallback: %+v", r)
	}
}

func TestFallbackModelWhenFirstFails(t *testing.T) {
	f := newFake(t)
	f.fail[defaultModels.Vision] = true
	e := engineFor(t, f)
	path := write(t, "a.png", []byte("\x89PNGabc"))
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Photo, Path: path})
	if r.Status != OK || r.Via != defaultModels.VisionFallback {
		t.Fatalf("fallback: %+v", r)
	}
}

func TestFailureIsUnparsedAndNotCached(t *testing.T) {
	f := newFake(t)
	f.fail[defaultModels.Vision], f.fail[defaultModels.VisionFallback] = true, true
	e := engineFor(t, f)
	path := write(t, "a.png", []byte("\x89PNGabc"))
	it := Item{Owner: "o", Key: "k", Kind: Photo, Path: path}
	if r := e.Understand(context.Background(), it); r.Status != Unparsed || r.Text != "" {
		t.Fatalf("want unparsed: %+v", r)
	}
	f.fail = map[string]bool{}
	if r := e.Understand(context.Background(), it); r.Status != OK {
		t.Fatalf("a failure is retried, not remembered: %+v", r)
	}
}

func TestDailyBudget(t *testing.T) {
	f := newFake(t)
	f.cost = 0.02
	e := engineFor(t, f)
	e.DailyUSD = 0.03
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	e.Now = func() time.Time { return now }
	read := func(n int) Result {
		return e.Understand(context.Background(), Item{Owner: "o", Kind: Photo, Path: write(t, "a.png", []byte(fmt.Sprintf("\x89PNG%d", n)))})
	}
	if r := read(1); r.Status != OK {
		t.Fatalf("first: %+v", r)
	}
	if r := read(2); r.Status != OK {
		t.Fatalf("second fits the estimate: %+v", r)
	}
	if r := read(3); r.Status != Skipped || r.Why != "daily budget" {
		t.Fatalf("third is over the budget: %+v", r)
	}
	if got := e.Spent("o"); got < 0.04 || got > 0.05 {
		t.Fatalf("spent %v", got)
	}
	now = now.Add(24 * time.Hour)
	if r := read(4); r.Status != OK {
		t.Fatalf("a new day: %+v", r)
	}
	// A negative budget leaves only the free means.
	e2 := engineFor(t, f)
	e2.DailyUSD = -1
	if r := e2.Understand(context.Background(), Item{Owner: "o", Kind: Photo, Path: write(t, "b.png", []byte("\x89PNGzz"))}); r.Status != Skipped {
		t.Fatalf("no spending: %+v", r)
	}
}

func TestOversizeIsSkippedWithoutFile(t *testing.T) {
	e := engineFor(t, newFake(t))
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Voice, Size: MaxVoiceBytes + 1})
	if r.Status != Skipped || r.Why != "too long" {
		t.Fatalf("%+v", r)
	}
}

func TestDocuments(t *testing.T) {
	f := newFake(t)
	e := engineFor(t, f)
	docx := zipOf(t, "plan.docx", map[string]string{"word/document.xml": `<w:document xmlns:w="x"><w:body><w:p><w:r><w:t>Пункт 1: оплатить счёт</w:t></w:r></w:p><w:p><w:r><w:t>Срок: 20 декабря</w:t></w:r></w:p></w:body></w:document>`})
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Document, Path: docx, Name: "plan.docx"})
	if r.Status != OK || !strings.Contains(r.Text, "Срок: 20 декабря") || r.CostUSD != 0 || f.calls.Load() != 0 {
		t.Fatalf("docx: %+v", r)
	}
	xlsx := zipOf(t, "t.xlsx", map[string]string{
		"xl/workbook.xml":          `<workbook><sheets><sheet name="Бюджет"/></sheets></workbook>`,
		"xl/sharedStrings.xml":     `<sst><si><t>Статья</t></si><si><t>Аренда</t></si></sst>`,
		"xl/worksheets/sheet1.xml": `<worksheet><sheetData><row><c t="s"><v>0</v></c><c><v>Сумма</v></c></row><row><c t="s"><v>1</v></c><c><v>42000</v></c></row></sheetData></worksheet>`})
	r = e.Understand(context.Background(), Item{Owner: "o", Kind: Document, Path: xlsx, Name: "t.xlsx"})
	if r.Status != OK || !strings.Contains(r.Text, "Аренда | 42000") || !strings.Contains(r.Text, "Бюджет") {
		t.Fatalf("xlsx: %+v", r)
	}
	txt := write(t, "n.txt", []byte("Созвон в среду в 15:00"))
	r = e.Understand(context.Background(), Item{Owner: "o", Kind: Document, Path: txt, Name: "n.txt", Mime: "text/plain"})
	if r.Status != OK || r.Text != "Созвон в среду в 15:00" {
		t.Fatalf("txt: %+v", r)
	}
	long := write(t, "long.txt", []byte(strings.Repeat("Договор поставки. ", 600)))
	r = e.Understand(context.Background(), Item{Owner: "o", Kind: Document, Path: long, Name: "long.txt"})
	if r.Status != OK || !strings.HasPrefix(r.Text, "Выжимка: краткая суть") {
		t.Fatalf("long: %+v", r)
	}
	bad := write(t, "x.bin", []byte("\x00\x01"))
	if r = e.Understand(context.Background(), Item{Owner: "o", Kind: Document, Path: bad, Name: "x.bin"}); r.Status != Unparsed {
		t.Fatalf("unknown format: %+v", r)
	}
}

func TestLinkRefusesPrivateAddresses(t *testing.T) {
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html><title>секрет</title><body>внутри</body></html>"))
	}))
	defer page.Close()
	e := engineFor(t, newFake(t))
	for _, u := range []string{page.URL, "http://localhost/x", "http://169.254.169.254/latest/meta-data", "ftp://example.com/a", "http://10.0.0.1/"} {
		r := e.Understand(context.Background(), Item{Owner: "o", Kind: Link, URL: u})
		if r.Status == OK {
			t.Errorf("%s was read: %+v", u, r)
		}
	}
	// The source's own preview is kept when the page cannot be fetched.
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Link, URL: "http://localhost/x", Preview: "Заметка. Релиз 12 декабря"})
	if r.Status != Unparsed {
		t.Fatalf("a private address is refused even with a preview: %+v", r)
	}
}

func TestPageText(t *testing.T) {
	p := pageText(strings.NewReader(`<html><head><title>Релиз</title><meta name="description" content="Что нового"><script>var a=1</script></head>
<body><nav>меню</nav><h1>Версия 2</h1><p>Дата выхода 12 декабря.</p><footer>футер</footer></body></html>`))
	if p.Title != "Релиз" || p.Desc != "Что нового" || !strings.Contains(p.Body, "Дата выхода 12 декабря.") ||
		strings.Contains(p.Body, "меню") || strings.Contains(p.Body, "var a") || strings.Contains(p.Body, "футер") {
		t.Fatalf("%+v", p)
	}
}

func TestPublicAddr(t *testing.T) {
	for _, bad := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "172." + "16.5.5", "169.254.169.254", "100.64.0.1", "::1", "fe80::1", "0.0.0.0", "::ffff:127.0.0.1"} {
		if a, err := parseAddr(bad); err != nil || publicAddr(a) {
			t.Errorf("%s must not be public", bad)
		}
	}
	if a, _ := parseAddr("93.184.216.34"); !publicAddr(a) {
		t.Error("a public address")
	}
}

func TestVoiceSubscriptionBeforeModels(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("no ffmpeg")
	}
	f := newFake(t)
	e := engineFor(t, f)
	path := filepath.Join(t.TempDir(), "tone.ogg")
	if out, err := exec.Command("ffmpeg", "-nostdin", "-v", "error", "-f", "lavfi", "-i", "sine=f=300:d=2", "-c:a", "libopus", path).CombinedOutput(); err != nil {
		t.Skipf("ffmpeg cannot make a tone: %s", out)
	}
	var pcmLen atomic.Int32
	e.Transcribe = func(_ context.Context, pcm []byte) (string, error) {
		pcmLen.Store(int32(len(pcm)))
		return "текст по подписке", nil
	}
	r := e.Understand(context.Background(), Item{Owner: "o", Kind: Voice, Path: path})
	if r.Status != OK || r.Via != "chatgpt" || r.Text != "текст по подписке" || r.CostUSD != 0 || f.calls.Load() != 0 {
		t.Fatalf("subscription: %+v calls=%d", r, f.calls.Load())
	}
	if n := pcmLen.Load(); n < 50000 || n > 70000 { // 2 s of 16 kHz 16-bit mono
		t.Fatalf("pcm of %d bytes", n)
	}
	// down: the models take over
	e2 := engineFor(t, f)
	e2.Transcribe = func(context.Context, []byte) (string, error) { return "", errors.New("down") }
	r = e2.Understand(context.Background(), Item{Owner: "o", Kind: Voice, Path: path})
	if r.Status != OK || r.Via == "chatgpt" || f.calls.Load() == 0 {
		t.Fatalf("fallback: %+v calls=%d", r, f.calls.Load())
	}
}
