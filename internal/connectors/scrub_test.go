package connectors

import (
	"strings"
	"testing"
	"time"
)

func TestScrub(t *testing.T) {
	rnd := strings.Repeat("abcdefghij", 3)
	hide := map[string]string{
		"Код подтверждения: 482913":     "482913",
		"код 12345, никому не говори":   "12345,",
		"пароль — qwerty123":            "qwerty123",
		"password=Hunter2x":             "Hunter2x",
		"вот gh" + "p_" + rnd:           rnd,
		"ключ s" + "k-ant-api03-" + rnd: rnd,
		"Authorization: Bearer " + rnd:  rnd,
		"jwt eyJhbGciOiJIUzI1" + ".eyJzdWIiOiIxMjM0NTY3ODkw" + ".dozjgNryP4J3jVmNHl0w5N": "eyJzdWIi",
		"карта 4242 4242 4242 4242 срок 12/30":                                           "4242 4242 4242",
		"sha 0123456789abcdef0123456789abcdef0123":                                       "0123456789abcdef0123",
		"Your login code is 123-456":                                                     "123-456",
	}
	for in, secret := range hide {
		got := Scrub(in)
		if strings.Contains(got, secret) || !strings.Contains(got, Hidden) {
			t.Errorf("Scrub(%q) = %q: the secret %q stays", in, got, secret)
		}
	}
	keep := []string{
		"Встречаемся в 15:30, номер заказа 12345",
		"созвон 27.12, вылет 9 или 10.01 в Сингапур на 4–5 дней",
		"Рома, пришлю итоги по рассылке до пятницы вечером",
		"код ревью завтра",
		"телефон 8 495 123 45 67",
	}
	for _, in := range keep {
		if got := Scrub(in); got != in {
			t.Errorf("Scrub(%q) = %q: a plain message changed", in, got)
		}
	}
}

// The text of an event leaves the connector without a secret in it, and the envelope carries it as «content» only.
func TestSealScrubsTheText(t *testing.T) {
	sp := Spec{ID: "chat", Events: []string{"chat.message"}}
	ev := Event{Type: "chat.message", ID: "1:1", Text: "Код подтверждения: 482913. Встречаемся в 15:30"}
	env, err := seal(sp, Instance{ID: "c1"}, "me", ev, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(env.Text, "482913") || !strings.Contains(env.Text, "15:30") {
		t.Fatalf("text: %q", env.Text)
	}
}

// A text Metis wrote in the person's name marks its event: caused_by=metis, so the sorting skips it.
func TestSealMarksWhatMetisMade(t *testing.T) {
	sp := Spec{ID: "wiki", Events: []string{"page.changed"}}
	ev := Event{Type: "page.changed", ID: "p1", Text: "Итоги недели\n\n" + MetisMark, Facts: map[string]string{"kind": "page"}}
	env, err := seal(sp, Instance{ID: "c1"}, "me", ev, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if env.Facts["caused_by"] != "metis" || env.Facts["kind"] != "page" {
		t.Fatalf("facts: %v", env.Facts)
	}
	plain, _ := seal(sp, Instance{ID: "c1"}, "me", Event{Type: "page.changed", ID: "p2", Text: "обычный текст"}, time.Now())
	if _, ok := plain.Facts["caused_by"]; ok {
		t.Fatalf("a plain text is not marked: %v", plain.Facts)
	}
}

// A fact key with an underscore (sent_by, chat_name, poll_total) goes through the seal: a connector's events keep them.
func TestSealKeepsFactKeysWithUnderscore(t *testing.T) {
	sp := Spec{ID: "chat", Events: []string{"chat.message"}}
	ev := Event{Type: "chat.message", ID: "1:2", Facts: map[string]string{"sent_by": "metis", "chat_name": "C-Level", "poll_total": "3"}}
	env, err := seal(sp, Instance{ID: "c1"}, "me", ev, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if env.Facts["sent_by"] != "metis" || env.Facts["chat_name"] != "C-Level" || env.Facts["poll_total"] != "3" {
		t.Fatalf("facts: %v", env.Facts)
	}
}
