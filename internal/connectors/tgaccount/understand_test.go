package tgaccount

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gotd/td/tg"

	attach "github.com/ly-solutions/harnessly/internal/attachread"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
)

func docOf(mime string, attrs ...tg.DocumentAttributeClass) *tg.MessageMediaDocument {
	return &tg.MessageMediaDocument{Document: &tg.Document{ID: 5, AccessHash: 1, MimeType: mime, Size: 1000, Attributes: attrs}}
}

func TestPiecesOfKinds(t *testing.T) {
	kind := func(media tg.MessageMediaClass) attach.Kind {
		m := &tg.Message{ID: 1, PeerID: &tg.PeerUser{UserID: 7}}
		m.SetMedia(media)
		for _, p := range piecesOf(m) {
			if p.what == "media" {
				return p.item.Kind
			}
		}
		return ""
	}
	photo := &tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 1, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", Size: 100}}}}
	cases := []struct {
		name  string
		media tg.MessageMediaClass
		want  attach.Kind
	}{
		{"photo", photo, attach.Photo},
		{"voice", docOf("audio/ogg", &tg.DocumentAttributeAudio{Voice: true, Duration: 12}), attach.Voice},
		{"music is not read", docOf("audio/mpeg", &tg.DocumentAttributeAudio{Title: "Song", Duration: 200}), ""},
		{"round video", docOf("video/mp4", &tg.DocumentAttributeVideo{RoundMessage: true, Duration: 8}), attach.Video},
		{"sticker", docOf("image/webp", &tg.DocumentAttributeSticker{}), ""},
		{"gif", docOf("video/mp4", &tg.DocumentAttributeAnimated{}, &tg.DocumentAttributeVideo{Duration: 3}), ""},
		{"pdf", docOf("application/pdf", &tg.DocumentAttributeFilename{FileName: "plan.pdf"}), attach.Document},
		{"docx by name", docOf("application/octet-stream", &tg.DocumentAttributeFilename{FileName: "a.docx"}), attach.Document},
		{"archive", docOf("application/zip", &tg.DocumentAttributeFilename{FileName: "a.zip"}), ""},
		{"picture as a file", docOf("image/png", &tg.DocumentAttributeFilename{FileName: "a.png"}), attach.Photo},
	}
	for _, c := range cases {
		if got := kind(c.media); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMessageLinks(t *testing.T) {
	// The entity offsets are in UTF-16 units: an emoji takes two.
	m := &tg.Message{Message: "😀 смотри https://example.com/a?b=1, и всё", Entities: []tg.MessageEntityClass{&tg.MessageEntityURL{Offset: 10, Length: 25}}}
	got := messageLinks(m)
	if len(got) != 1 || got[0] != "https://example.com/a?b=1" {
		t.Fatalf("%q", got)
	}
	m = &tg.Message{Message: "see https://example.com/doc. ok"}
	if got := messageLinks(m); len(got) != 1 || got[0] != "https://example.com/doc" {
		t.Fatalf("regexp: %q", got)
	}
	for _, l := range []string{"https://t.me/x/1", "tg://resolve?domain=x", "https://example.com/a.zip", "ftp://x/y"} {
		if !skipLink(l) {
			t.Errorf("%s is not worth reading", l)
		}
	}
	if skipLink("https://example.com/post") {
		t.Error("a page is read")
	}
}

func TestWorthReading(t *testing.T) {
	ev := func(f map[string]string, mine bool) connectors.Event { return connectors.Event{Facts: f, Mine: mine} }
	if worthReading(ev(map[string]string{"archived": "true"}, false)) || worthReading(ev(map[string]string{"muted": "true"}, false)) {
		t.Error("archived and muted chats are not read")
	}
	if !worthReading(ev(map[string]string{"muted": "true", "mentioned": "true"}, false)) || !worthReading(ev(map[string]string{"muted": "true"}, true)) ||
		!worthReading(ev(map[string]string{"chat": "private"}, false)) {
		t.Error("what is addressed to the person is read")
	}
}

func fakeRouter(t *testing.T, answer string) string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": answer}}},
			"usage": map[string]float64{"cost": 0.0004}})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestEventGetsContentAndSignalsAndReadsShowIt(t *testing.T) {
	in := instance(t, nil, nil)
	b := bookOf(in)
	b.learn([]tg.UserClass{&tg.User{ID: 7, AccessHash: 1, FirstName: "Ann"}}, nil)
	e := &attach.Engine{Dir: t.TempDir(), API: fakeRouter(t, "Описание: чек.\nТекст: оплатить до 15.12 в 18:00"),
		Key: func(context.Context) (string, error) { return "k", nil }}
	SetAttachments(e)
	t.Cleanup(func() { SetAttachments(nil) })

	m := &tg.Message{ID: 3, Date: 1700000000, PeerID: &tg.PeerUser{UserID: 7}, Message: "вот"}
	m.SetMedia(&tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 1, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", Size: 100}}}})
	// Before it is read the message shows no content.
	if got := lines(b, 1, []tg.NotEmptyMessage{m}, false); strings.Contains(got, "↳") {
		t.Fatalf("unread: %s", got)
	}
	// The result of an earlier read of the file (the event path puts it under the message's key).
	file := filepath.Join(t.TempDir(), "p.jpg")
	_ = os.WriteFile(file, []byte("\xff\xd8\xffJPEG"), 0o600)
	e.Understand(context.Background(), attach.Item{Owner: b.owner, Key: msgKey(7, 3, "media"), Kind: attach.Photo, Path: file})

	ev := connectors.Event{Facts: map[string]string{dotsignal.Fact: dotsignal.None}}
	b.enrich(context.Background(), nil, 7, m, &ev)
	if ev.Facts[ContentFact] != "photo:ok" {
		t.Fatalf("fact: %v", ev.Facts)
	}
	if sig := ev.Facts[dotsignal.Fact]; !strings.Contains(sig, dotsignal.Time) {
		t.Fatalf("the date on the picture reaches the signals: %q", sig)
	}
	got := lines(b, 1, []tg.NotEmptyMessage{m}, false)
	if !strings.Contains(got, "↳ на картинке (прочитано автоматически): Описание: чек.\n    Текст: оплатить до 15.12 в 18:00") {
		t.Fatalf("lines:\n%s", got)
	}
	// The text never goes into the facts.
	for k, v := range ev.Facts {
		if strings.Contains(v, "15.12") {
			t.Errorf("fact %s carries the text", k)
		}
	}
}

func TestNoEngineChangesNothing(t *testing.T) {
	SetAttachments(nil)
	in := instance(t, nil, nil)
	b := bookOf(in)
	m := &tg.Message{ID: 3, PeerID: &tg.PeerUser{UserID: 7}, Message: "x"}
	m.SetMedia(&tg.MessageMediaPhoto{Photo: &tg.Photo{ID: 1, Sizes: []tg.PhotoSizeClass{&tg.PhotoSize{Type: "x", Size: 100}}}})
	ev := connectors.Event{Facts: map[string]string{}}
	b.enrich(context.Background(), nil, 7, m, &ev)
	if _, ok := ev.Facts[ContentFact]; ok || b.contentLines(7, 3, m) != "" {
		t.Fatal("without the engine the message is as before")
	}
}
