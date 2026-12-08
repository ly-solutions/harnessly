package dot

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleDigest = `{
 "kind":"daily_digest",
 "sections":[
  {"title":"Поездка","points":[{"label":"Перенесли вылет.","text":"Рейс вылетает в 10:15. Проверь пересадку.","area":"life","source":"Уведомление о рейсе","url":"https://example.com/flight","at":"2026-12-05T08:42:00+03:00","action":"Проверить рейс"}]},
  {"title":"Работа","points":[{"label":"Смета ждёт проверки.","text":"До согласования в 17:00 нужно назначить проверяющего.","area":"work","source":"Задача по смете","url":"https://example.com/review","at":"2026-12-05T08:55:00+03:00","action":"Открыть задачу"}]}
 ]
}`

var morningDigest = RoutineStart{Digest: DigestMorning, DigestName: "Алекс"}

func TestDailyDigest(t *testing.T) {
	report := WorkerReport{Body: digestHeading(DigestMorning, "Алекс"), Result: decodeResult(sampleDigest)}
	if got := digestProblems(morningDigest, report); len(got) > 0 {
		t.Fatalf("valid morning: %v", got)
	}
	report.Body = "Проверь, что важно"
	report.Result.Sections[0].Points[0].URL = ""
	report.Result.Sections[0].Points[0].At = "2026-12-05T08:42:00Z"
	report.Result.Sections[0].Points[0].Action = "триггер"
	report.Result.Sections[0].Points[0].Tree = json.RawMessage(`{"type":"unknown"}`)
	report.Result.Sections[1].Points = nil
	got := strings.Join(digestProblems(morningDigest, report), "\n")
	for _, want := range []string{"шапка", "пункт 1: нет источника", "пункт 1: нет времени", "пункт 1: нет одного", "пункт 1: виджет", `раздел "Работа" пуст`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	empty := WorkerReport{Body: digestEmpty(DigestEvening), Result: &Result{Kind: "daily_digest"}}
	evening := RoutineStart{Digest: DigestEvening}
	if got := digestProblems(evening, empty); len(got) > 0 {
		t.Fatalf("valid empty evening: %v", got)
	}
	empty.Quiet = true
	if got := digestProblems(evening, empty); len(got) == 0 {
		t.Fatal("quiet skipped the empty-day line")
	}
}

func TestDailyDigestDraftValidationAndActions(t *testing.T) {
	raw := `{
		"kind":"daily_digest",
		"sections":[
			{"title":"Кому ответить","points":[
				{
					"label":"Тимофей ждёт ответ по статистике.",
					"text":"Процент 84% считается от оплаченных гостей (189), а не от 300 с пригласительными.",
					"area":"work",
					"source":"Организатор Тимофей",
					"url":"https://t.me/c/123/45",
					"at":"2026-12-08T02:38:00+03:00",
					"action":"Открыть чат",
					"draft":{"recipient":"Организатор Тимофей","text":"Тимофей, привет! Проверили расчёт: 84% берётся от 189 оплаченных гостей.\nПригласительные идут отдельной строкой.","chatId":"-100123456"}
				},
				{
					"label":"Письмо от партнёра.",
					"text":"Просит подтвердить слот на четверг.",
					"area":"work",
					"source":"Почта",
					"url":"https://mail.example.com/1",
					"at":"2026-12-08T08:10:00+03:00",
					"action":"Открыть письмо",
					"draft":{"recipient":"Иван","text":"Подтверждаю четверг в 15:00 МСК."}
				}
			]}
		]
	}`
	rep := WorkerReport{Body: digestHeading(DigestMorning, "Алекс"), Result: decodeResult(raw)}
	if got := digestProblems(morningDigest, rep); len(got) > 0 {
		t.Fatalf("valid draft digest: %v", got)
	}
	applyResultActions(&rep)
	if len(rep.Actions) != 1 || rep.Actions[0].ID != "digest_send_0" || rep.Actions[0].Kind != "send_tg" || rep.Actions[0].Payload != "-100123456" {
		t.Fatalf("actions: %+v", rep.Actions)
	}
	if rep.Result.Sections[0].Points[0].Draft.ActionID != "digest_send_0" {
		t.Fatalf("point 0 actionId: %+v", rep.Result.Sections[0].Points[0].Draft)
	}
	if rep.Result.Sections[0].Points[1].Draft.ActionID != "" {
		t.Fatalf("point 1 without chatId got actionId: %+v", rep.Result.Sections[0].Points[1].Draft)
	}

	bad := decodeResult(raw)
	bad.Sections[0].Points[0].Draft.Recipient = ""
	bad.Sections[0].Points[0].Draft.ChatID = "@timofey"
	bad.Sections[0].Points[1].Draft.Text = "   "
	got := strings.Join(digestProblems(morningDigest, WorkerReport{Body: digestHeading(DigestMorning, "Алекс"), Result: bad}), "\n")
	for _, want := range []string{"пункт 1: черновику нужен адресат", "пункт 1: chatId черновика", "пункт 2: черновику нужен непустой текст"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
}

func TestDailyDigestSendDraftPerPoint(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	raw := `{
		"kind":"daily_digest",
		"sections":[
			{"title":"Кому ответить","points":[
				{
					"label":"Тимофей ждёт ответ.",
					"text":"Проверили формулу процента.",
					"area":"work",
					"source":"Организатор Тимофей",
					"url":"https://t.me/c/123/45",
					"at":"2026-12-08T02:38:00+03:00",
					"action":"Открыть чат",
					"draft":{"recipient":"Организатор Тимофей","text":"Исходный текст Тимофею","chatId":"-10012345"}
				},
				{
					"label":"Дашборд ждёт ответ.",
					"text":"Остался открытый вопрос про q5.",
					"area":"life",
					"source":"Дашборд",
					"url":"https://t.me/dashbord",
					"at":"2026-12-08T00:39:00+03:00",
					"action":"Открыть переписку",
					"draft":{"recipient":"Дашборд","text":"Привет! Под q5 имел в виду пятый квартал.","chatId":"987654"}
				}
			]}
		]
	}`
	rep := WorkerReport{Body: digestHeading(DigestMorning, ""), Result: decodeResult(raw)}
	applyResultActions(&rep)
	msg, err := s.AppendMessage(ctx, Message{
		UserID:  "u1",
		Role:    RoleDot,
		Body:    rep.Body,
		Result:  rep.Result,
		Actions: rep.Actions,
	})
	if err != nil {
		t.Fatal(err)
	}
	var delivered []string
	s.d.SendTelegram = func(_ context.Context, owner, chat, text string) error {
		delivered = append(delivered, owner+"/"+chat+"/"+text)
		return nil
	}
	edited := "Отредактированный ответ Тимофею."
	for i := 0; i < 2; i++ {
		updated, err := s.completeMessageAction(ctx, "u1", msg.ID, "digest_send_0", "", &edited)
		if err != nil {
			t.Fatalf("send first draft (attempt %d): %v", i, err)
		}
		if !updated.Actions[0].Done || updated.Actions[1].Done {
			t.Fatalf("unexpected action states: %+v", updated.Actions)
		}
		if updated.Result.Sections[0].Points[0].Draft.Text != edited {
			t.Fatalf("first draft text not updated: %+v", updated.Result.Sections[0].Points[0].Draft)
		}
		if updated.Result.Sections[0].Points[1].Draft.Text != "Привет! Под q5 имел в виду пятый квартал." {
			t.Fatalf("second draft text mutated: %+v", updated.Result.Sections[0].Points[1].Draft)
		}
	}
	updated, err := s.completeMessageAction(ctx, "u1", msg.ID, "digest_send_1", "", nil)
	if err != nil {
		t.Fatalf("send second draft: %v", err)
	}
	if !updated.Actions[0].Done || !updated.Actions[1].Done {
		t.Fatalf("both actions should be done: %+v", updated.Actions)
	}
	if len(delivered) != 2 ||
		delivered[0] != "u1/-10012345/"+edited ||
		delivered[1] != "u1/987654/Привет! Под q5 имел в виду пятый квартал." {
		t.Fatalf("delivered: %q", delivered)
	}
}

func TestDigestContextIncludesPendingDrafts(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()
	if _, err := s.AppendMessage(ctx, Message{
		UserID:     "u1",
		Role:       RoleDot,
		Body:       "Черновик для Тимофея",
		Attachment: &Attachment{Kind: "draft", Title: "Организатор Тимофей", Preview: "Проверили расчёт.", Meta: map[string]string{"telegramChat": "-100777"}},
		Actions:    []ActionButton{{ID: "send_tg", Kind: "send_tg", Label: "Отправить"}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendMessage(ctx, Message{
		UserID:     "u1",
		Role:       RoleDot,
		Body:       "Уже отправленный черновик",
		Attachment: &Attachment{Kind: "draft", Title: "Закрытый чат", Preview: "Уже ушло.", Meta: map[string]string{"telegramChat": "-100888"}},
		Actions:    []ActionButton{{ID: "send_tg", Kind: "send_tg", Label: "Отправить", Done: true}},
	}); err != nil {
		t.Fatal(err)
	}
	out := s.digestContext(ctx, "u1")
	if !strings.Contains(out, "-100777") || !strings.Contains(out, "Проверили расчёт.") {
		t.Fatalf("pending draft missing from digestContext: %s", out)
	}
	if strings.Contains(out, "-100888") || strings.Contains(out, "Уже ушло.") {
		t.Fatalf("already-sent draft leaked into digestContext: %s", out)
	}
}

// METIS_EVAL_OUTPUT points to the synthetic model responses. Judge them using the production validator and the day's reference.
func TestDailyDigestModelOutputs(t *testing.T) {
	dir := os.Getenv("METIS_EVAL_OUTPUT")
	if dir == "" {
		t.Skip("set METIS_EVAL_OUTPUT to the synthetic responses folder")
	}
	for _, model := range []string{"claude-haiku-5-5", "gpt-6-luna", "gpt-6.2-sol", "claude-sonnet-5-5"} {
		t.Run(model, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dir, model+".json"))
			if err != nil {
				t.Fatal(err)
			}
			body := strings.TrimSpace(string(raw))
			body = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(body, "```json"), "```"))
			var output struct {
				Summary string
				Result  *Result
			}
			if err := json.Unmarshal([]byte(body), &output); err != nil {
				t.Fatal(err)
			}
			if got := digestProblems(morningDigest, WorkerReport{Body: output.Summary, Result: output.Result}); len(got) > 0 {
				t.Fatalf("validation: %v", got)
			}
			want := decodeResult(sampleDigest)
			if len(output.Result.Sections) != len(want.Sections) {
				t.Fatalf("sections: %+v", output.Result.Sections)
			}
			for i, section := range output.Result.Sections {
				reference := want.Sections[i]
				if section.Title != reference.Title || len(section.Points) != 1 {
					t.Fatalf("section %d: %+v", i, section)
				}
				point, expected := section.Points[0], reference.Points[0]
				if point.URL != expected.URL || point.At != expected.At || point.Area != expected.Area {
					t.Errorf("section %q: %+v", section.Title, point)
				}
			}
		})
	}
}
