package convo

import (
	"context"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/sessionmeta"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// turn plays one message of the person and the agent's answer to it, to the turn's end.
func (r *rig) turn(message, answer string) {
	r.t.Helper()
	r.tick(time.Second)
	r.user(message)
	r.tick(time.Second)
	r.say(answer)
	r.turnEnd()
	r.tick(time.Second)
}

// titledChat is a chat named «Форма оплаты» after its first turn; asks collects what the titler was asked after it.
func titledChat(t *testing.T, answer func(TitleAsk) string) (*rig, *[]TitleAsk) {
	t.Helper()
	r := newRig(t)
	asks := &[]TitleAsk{}
	r.deps = func(d *Deps) {
		d.Meta = &sessionmeta.Reader{}
		d.Titler = func(ask TitleAsk) (string, error) {
			if ask.Now == "" {
				return "Форма оплаты", nil
			}
			*asks = append(*asks, ask)
			return answer(ask), nil
		}
	}
	r.rt = r.runtime()
	r.named("Сделай форму оплаты")
	r.settle(wire.StateReady)
	r.turn("Сделай форму оплаты картой", "Форма готова")
	r.tick(titleWait)
	r.tick(time.Second) // a read of the transcript was under way when the title was due
	if got := r.record().Title; got != "Форма оплаты" {
		t.Fatalf("the first title: %q", got)
	}
	return r, asks
}

func moveSubject(r *rig) {
	r.turn("Теперь разберись, отчего ночной бэкап базы падает", "Смотрю журнал")
	r.turn("Проверь расписание cron и место на диске сервера", "Диск полон")
	r.turn("Почисти старые архивы и запусти бэкап вручную", "Бэкап прошёл")
}

func TestAChatWhoseSubjectChangedIsNamedAnewOnce(t *testing.T) {
	r, asks := titledChat(t, func(TitleAsk) string { return "Ночной бэкап базы" })
	r.turn("Добавь в форму оплаты поле для промокода", "Добавил")
	r.tick(subjectEvery)
	moveSubject(r)
	if len(*asks) != 1 || (*asks)[0].Now != "Форма оплаты" || len((*asks)[0].Recent) < subjectPrompts {
		t.Fatalf("asked: %+v", *asks)
	}
	if rec := r.record(); rec.Title != "Ночной бэкап базы" || rec.TitleSource != wire.TitleFromAgent {
		t.Fatalf("%q %q", rec.Title, rec.TitleSource)
	}
	// Claude's first ai-title, or an old one read again after a restart, does not put another name back.
	r.raw(`{"type":"ai-title","aiTitle":"Payment form","sessionId":"s"}`)
	r.tick(metaEvery)
	r.rt.Stop()
	r.rt = r.runtime()
	if err := r.rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	r.tick(metaEvery)
	r.tick(metaRestEvery)
	if got := r.record().Title; got != "Ночной бэкап базы" {
		t.Fatalf("after a restart: %q", got)
	}
	// The same subject goes on: nobody is asked.
	r.settle(wire.StateReady)
	r.tick(subjectEvery)
	r.turn("Сделай бэкап базы каждую ночь в три часа", "Готово")
	r.turn("Пришли письмо, когда бэкап базы не прошёл", "Готово")
	r.turn("Храни ночные бэкапы базы тридцать дней", "Готово")
	if len(*asks) != 1 {
		t.Fatalf("asked again: %+v", (*asks)[1:])
	}
}

func TestATitleIsKeptWhenTheModelSaysSoAndNotAskedAboutAtEveryTurn(t *testing.T) {
	r, asks := titledChat(t, func(TitleAsk) string { return "" })
	r.tick(subjectEvery)
	upserts := r.record().Title
	moveSubject(r)
	r.turn("Настрой мониторинг памяти на всех узлах кластера", "Готово")
	r.turn("Подключи алерты телеграма дежурной смене", "Готово")
	r.turn("Обнови сертификаты почтового шлюза компании", "Готово")
	if len(*asks) != 1 || r.record().Title != upserts {
		t.Fatalf("one look within %v: %d, %q", subjectEvery, len(*asks), r.record().Title)
	}
}

func TestATitleThePersonWroteIsNeverMadeAnew(t *testing.T) {
	for _, where := range []string{"here", "in the agent"} {
		t.Run(where, func(t *testing.T) {
			r, asks := titledChat(t, func(TitleAsk) string { return "Другое" })
			if where == "here" {
				r.do(wire.ConversationRenameCmd{OpID: "ren", ID: r.id, Title: "Моё имя"})
			} else {
				r.raw(`{"type":"custom-title","customTitle":"Моё имя","sessionId":"s"}`)
				r.tick(metaEvery)
			}
			r.tick(subjectEvery)
			moveSubject(r)
			if got := r.record().Title; len(*asks) != 0 || got != "Моё имя" {
				t.Fatalf("asked %d times, %q", len(*asks), got)
			}
		})
	}
}

func TestTheSettingTurnsAutomaticTitlesOff(t *testing.T) {
	r := newRig(t)
	on, calls := false, 0
	r.deps = func(d *Deps) {
		d.Meta = &sessionmeta.Reader{}
		d.AutoTitles = func() bool { return on }
		d.Titler = func(TitleAsk) (string, error) { calls++; return "made", nil }
	}
	r.rt = r.runtime()
	r.named("first words")
	r.settle(wire.StateReady)
	r.raw(`{"type":"ai-title","aiTitle":"Agent's title","sessionId":"s"}`)
	r.turn("first words", "answer")
	r.tick(titleWait * 2)
	if got := r.record().Title; calls != 0 || got != "first words" {
		t.Fatalf("off: %d calls, %q", calls, got)
	}
	// Turned on, nothing is renamed until the chat goes on, and then by the title the agent had given it.
	on = true
	r.tick(titleWait * 2)
	if got := r.record().Title; got != "first words" {
		t.Fatalf("no chat is renamed by the setting itself: %q", got)
	}
	r.turn("more", "answer")
	r.tick(titleWait * 2)
	if got := r.record().Title; calls != 0 || got != "Agent's title" {
		t.Fatalf("on: %d calls, %q", calls, got)
	}
}

func TestTheNameGivenInCodexIsThePersons(t *testing.T) {
	r, asks := titledChat(t, func(TitleAsk) string { return "Другое" })
	name := ""
	r.rt.d.SessionName = func(c wire.Conversation) (string, time.Time) {
		if c.AgentSessionID != "sess-1" {
			t.Errorf("asked of session %q", c.AgentSessionID)
		}
		return name, time.Time{}
	}
	if err := r.rt.call(context.Background(), r.id, func(c *conv, _ time.Time) {
		c.rec.Provider, c.rec.AgentSessionID = wire.ProviderCodex, "sess-1"
	}); err != nil {
		t.Fatal(err)
	}
	r.tick(nameEvery)
	if got := r.record().Title; got != "Форма оплаты" {
		t.Fatalf("no name: %q", got)
	}
	name = "Моё имя"
	r.tick(nameEvery)
	if got := r.record().Title; got != "Моё имя" || len(*asks) != 0 {
		t.Fatalf("%q, asked %d", got, len(*asks))
	}
}

func TestRuleTitleNamesAChatWithoutAModel(t *testing.T) {
	for text, want := range map[string]string{
		"Привет! почини сборку на CI":                                  "Почини сборку на CI",
		"Добрый день,\n\nНужно перенести лендинг. Макет во вложении.":  "Нужно перенести лендинг",
		"Hi there, can you check why the build is red? It broke today": "Can you check why the build is red?",
		"```\npanic: nil map\n```\nОткуда эта паника":                  "Откуда эта паника",
		"## Fix login flow": "Fix login flow",
		"посмотри https://www.example.org/acme/app/issues/5?x=1 и ответь": "посмотри example.org и ответь",
		"Привет": "Привет",
		"Сделай страницу со списком заказов, фильтрами, поиском и выгрузкой в CSV": "Сделай страницу со списком заказов, фильтрами, поиском и…",
	} {
		if got := ruleTitle(text); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
}

func TestSubjectMovedCountsWordsNotTurns(t *testing.T) {
	for _, c := range []struct {
		before, now []string
		want        bool
	}{
		{[]string{"Сделай форму оплаты"}, []string{"Добавь в форму оплаты промокод", "Проверь оплату картой"}, false},
		{[]string{"Сделай форму оплаты"}, []string{"Почему падает ночной бэкап базы", "Почисти архивы сервера"}, true},
		{[]string{"Fix the login form"}, []string{"ok", "thanks", "go on please"}, false},
		{[]string{"登录表单"}, []string{"数据库备份失败", "清理服务器日志"}, true},
	} {
		if got := subjectMoved(c.before, c.now); got != c.want {
			t.Errorf("%v -> %v: %v", c.before, c.now, got)
		}
	}
}
