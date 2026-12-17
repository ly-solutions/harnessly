package dot

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

func TestBECKnownContactAutoVerifiesLowRiskMessageOnly(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 9, 20, 0)

	// Register a known stakeholder and a known dot_source.
	prof, err := s.GetUserProfile(ctx, "u1")
	if err != nil {
		t.Fatal(err)
	}
	prof.Stakeholders = []Stakeholder{{Ref: "tg:1001", Name: "Рома", Tier: "work"}}
	if _, err := s.SaveUserProfile(ctx, "u1", prof, prof.ProfileVersion, "person"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpsertSource(ctx, "u1", SourceInput{
		Kind:    "telegram",
		Locator: "tg:-100555",
		Title:   "Курсач без научруков",
	}); err != nil {
		t.Fatal(err)
	}
	// Also seed a prior outgoing bus_event (mine=1) for chat 2002.
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO bus_events
		(seq, id, owner_id, org_id, type, source, connection, ext, fingerprint, at, received_at, actor, url, thread, ref, mine, facts, via, machine_id)
		VALUES (1, 'ev1', 'u1', '', 'chat.message', 'telegram-account', '', 'tg:2002:10', 'fp1', ?, ?, 'me', '', '2002', '', 1, '{}', '', '')`,
		store.Ms(*now), store.Ms(*now)); err != nil {
		t.Fatal(err)
	}

	// 1. Low-risk message to known stakeholder (Рома) -> server sets RecipientVerified=true.
	mKnown, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Напомнить Роме про презентацию", SourceKind: SourceExternal,
		PreparedAction: &dotreport.PreparedAction{
			Kind:      "message",
			Channel:   "telegram",
			Recipient: "Рома",
			DraftBody: "Привет, презентация готова?",
			RiskLevel: "low",
			Payload:   map[string]any{"chatId": "1001"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !mKnown.PreparedAction.RecipientVerified {
		t.Fatalf("expected known stakeholder low-risk message to be auto-verified")
	}
	// Confirm works in 1 click (verifiedOverride=false).
	if res, err := s.ConfirmPreparedAction(ctx, "u1", mKnown.ID, mKnown.PreparedAction.IdempotencyKey, false); err != nil || !res.Confirmed {
		t.Fatalf("expected 1-click confirm for known contact low-risk message, got res=%+v err=%v", res, err)
	}

	// 2. Low-risk message to chat from prior mine=1 bus_event -> auto-verified.
	mMine, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Уточнить время", SourceKind: SourceExternal,
		PreparedAction: &dotreport.PreparedAction{
			Kind:      "message",
			Channel:   "telegram",
			Recipient: "Ваня",
			DraftBody: "Сегодня в 17:00 или 19:00?",
			RiskLevel: "low",
			Payload:   map[string]any{"chatId": "2002"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !mMine.PreparedAction.RecipientVerified {
		t.Fatalf("expected chat with prior mine=1 bus_event to be auto-verified")
	}

	// 3. Money/access message to KNOWN stakeholder (Рома) -> MUST NOT be auto-verified!
	mMoney, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Перевод Роме", SourceKind: SourceExternal,
		PreparedAction: &dotreport.PreparedAction{
			Kind:              "message",
			Channel:           "telegram",
			Recipient:         "Рома",
			RecipientVerified: true, // agent tries to claim verified
			DraftBody:         "Перевожу 15000 ₽ на карту",
			RiskLevel:         "low",
			Payload:           map[string]any{"chatId": "1001"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mMoney.PreparedAction.RecipientVerified || mMoney.PreparedAction.RiskLevel != "money_or_access" {
		t.Fatalf("money_or_access to known contact must require BEC check, got verified=%v risk=%q",
			mMoney.PreparedAction.RecipientVerified, mMoney.PreparedAction.RiskLevel)
	}

	// 4. Low-risk message to UNKNOWN contact -> MUST NOT be auto-verified!
	mUnknown, err := s.AppendMessage(ctx, Message{
		UserID: "u1", Role: RoleDot, Body: "Ответ незнакомцу", SourceKind: SourceExternal,
		PreparedAction: &dotreport.PreparedAction{
			Kind:              "message",
			Channel:           "telegram",
			Recipient:         "@unknown_reserve",
			RecipientVerified: true,
			DraftBody:         "Да, договорились",
			RiskLevel:         "low",
			Payload:           map[string]any{"chatId": "999999"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if mUnknown.PreparedAction.RecipientVerified {
		t.Fatalf("unknown contact must NOT be auto-verified")
	}
}

func TestEveningLinesDeduplicatesNearIdenticalDeadlinesWithoutOverDeduping(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	*now = mskAt(2026, 12, 9, 20, 45)
	dueDE2 := mskAt(2026, 12, 9, 22, 0)
	dueShtil := mskAt(2026, 12, 10, 18, 0)

	// Two separate cases with near-identical deadline labels at the same timestamp -> must collapse to 1.
	c1, err := s.CreateWatchItem(ctx, "u1", WatchItem{Title: "Учёба", Kind: KindCase})
	if err != nil {
		t.Fatal(err)
	}
	c2, err := s.CreateWatchItem(ctx, "u1", WatchItem{Title: "Data Engineering 2", Kind: KindCase})
	if err != nil {
		t.Fatal(err)
	}
	// Two distinct deliverables at the same deadline (R03 over-dedup trap) -> must stay 2 lines.
	c3, err := s.CreateWatchItem(ctx, "u1", WatchItem{Title: "ДЗ-8 код Штиль", Kind: KindCase})
	if err != nil {
		t.Fatal(err)
	}
	c4, err := s.CreateWatchItem(ctx, "u1", WatchItem{Title: "ДЗ-8 презентация Штиль", Kind: KindCase})
	if err != nil {
		t.Fatal(err)
	}

	addDeadline := func(caseID, label string, at time.Time) {
		t.Helper()
		if _, _, err := s.UpsertMark(ctx, "u1", caseID, CaseMark{
			Kind:   MarkDeadline,
			Label:  label,
			At:     store.Ms(at),
			Status: MarkFuture,
		}, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	addDeadline(c1.ID, "ДЗ-4 по Data Engineering 2", dueDE2)
	addDeadline(c2.ID, "дз 4 — Data Engineering 2", dueDE2)
	addDeadline(c3.ID, "ДЗ-8 код Штиль", dueShtil)
	addDeadline(c4.ID, "ДЗ-8 презентация Штиль", dueShtil)

	lines, err := s.EveningLines(ctx, "u1", *now)
	if err != nil {
		t.Fatal(err)
	}
	de2Count := 0
	shtilCount := 0
	for _, l := range lines {
		low := strings.ToLower(l.Text)
		if strings.Contains(low, "data engineering 2") {
			de2Count++
		}
		if strings.Contains(low, "штиль") {
			shtilCount++
		}
	}
	if de2Count != 1 {
		t.Fatalf("expected 1 deduplicated DE2 deadline line, got %d: %+v", de2Count, lines)
	}
	if shtilCount != 2 {
		t.Fatalf("expected 2 distinct deliverables for Shtil (no over-dedup), got %d: %+v", shtilCount, lines)
	}
}

func TestFormatFeedBodyWithFallbackAvoidsGenericSourcePlaceholder(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()

	// Seed a known source label in dot_sources for chat -100777.
	if _, err := s.UpsertSource(ctx, "u1", SourceInput{
		Kind:    "telegram",
		Locator: "tg:-100777",
		Title:   "Покой на смене в обсерватории",
	}); err != nil {
		t.Fatal(err)
	}

	// Empty facts.chat_name, but thread matches dot_sources -> resolves real chat label.
	rawCtx := `{"type":"chat.message","source":"telegram-account","thread":"-100777","actor":"бот","at":"2026-12-09T09:12:00Z","facts":{"chat":"group"}}`
	fb := s.originLabel(ctx, "u1", rawCtx)
	if fb != "Покой на смене в обсерватории" {
		t.Fatalf("originLabel from dot_sources = %q, want chat label", fb)
	}
	got := formatFeedBodyWithFallback("ДЗ-4 сдаётся в 22:00.", dotreport.Metadata{
		Action:     "Открой список дедлайнов",
		Source:     "https://t.me/c/777/42",
		SourceName: "источник",
		At:         "2026-12-09T09:12:00Z",
	}, fb)
	if strings.Contains(got, "[источник]") || !strings.Contains(got, "[Покой на смене в обсерватории](https://t.me/c/777/42)") {
		t.Fatalf("unexpected formatted body: %q", got)
	}

	// No PromptContext, empty SourceName, but valid URL -> derives label from URL instead of "источник".
	fromURL := formatFeedBodyWithFallback("Обновление по задаче.", dotreport.Metadata{
		Action:     "Проверь статус",
		Source:     "https://tracker.example.com/issue/HRN-2107",
		SourceName: "",
		At:         "2026-12-09T09:12:00Z",
	}, "")
	if !strings.Contains(fromURL, "[задача HRN-2107](https://tracker.example.com/issue/HRN-2107)") {
		t.Fatalf("expected URL-derived label, got %q", fromURL)
	}
}

func TestUncheckedItemAllowsCrossChatFactWithQuoteAndSortingPromptHasExactReadSyntax(t *testing.T) {
	// Cross-chat fact found in group chat (not present in trigger DM text) must be accepted when quote grounds numbers.
	crossOK := dotreport.Item{
		Text:   "Билеты туда на 31 января оформлены (PNR DZFZCR)",
		Quote:  "бронь Аэрофлота DZFZCR на 31 января оформлена",
		Source: "chat",
	}
	if why := uncheckedItem(crossOK, "вы вообще билеты-то купили?"); why != "" {
		t.Fatalf("expected cross-chat fact with grounded quote to pass, got %q", why)
	}
	// Cross-chat fact with ungrounded number must still be rejected.
	crossBadNum := dotreport.Item{
		Text:   "Билеты на 15 февраля оформлены",
		Quote:  "бронь Аэрофлота на 31 января оформлена",
		Source: "chat",
	}
	if why := uncheckedItem(crossBadNum, "вы вообще билеты-то купили?"); why == "" {
		t.Fatalf("expected cross-chat fact with ungrounded number to be rejected")
	}
	// Event-sourced item whose quote is missing from trigger event must still be rejected.
	eventMismatch := dotreport.Item{
		Text:   "Срок 12 декабря",
		Quote:  "срок 12 декабря",
		Source: "event",
	}
	if why := uncheckedItem(eventMismatch, "привет, как дела?"); why == "" {
		t.Fatalf("expected mismatched event quote to be rejected")
	}
	// Sorting prompt must include exact read command and quote schema field.
	for _, want := range []string{"harnessly connector read <id> search", `"quote":"дословная цитата"`} {
		if !strings.Contains(sortingStep, want) {
			t.Fatalf("sortingStep missing %q", want)
		}
	}
}

func TestCloseCaseCardMarksVisibleClosedTagAndClearsActions(t *testing.T) {
	s, _, _, _ := setupDot(t)
	ctx := context.Background()

	c, err := s.CreateWatchItem(ctx, "u1", WatchItem{Kind: KindCase, Title: "Поездка в Геш 2027"})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := s.AppendMessage(ctx, Message{
		UserID:      "u1",
		Role:        RoleDot,
		Body:        "Отправь Лизе ответ про даты дома",
		WatchItemID: c.ID,
		SourceKind:  SourceExternal,
		Actions:     []ActionButton{{ID: "reply", Label: "Ответить"}},
		PreparedAction: &dotreport.PreparedAction{
			Kind:      "message",
			Channel:   "telegram",
			Recipient: "Лиза",
			DraftBody: "Дом до 9-го",
			RiskLevel: "low",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO dot_case_state (case_id, user_id, card_message_id, attention, phase, lifecycle, version, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'open', 'finite', 1, 1, 1)
		ON CONFLICT (case_id) DO UPDATE SET card_message_id = excluded.card_message_id`, c.ID, "u1", msg.ID, AttnWaitsMe); err != nil {
		t.Fatal(err)
	}

	if err := s.CloseCaseCard(ctx, "u1", c.ID, "ты ответил в чате"); err != nil {
		t.Fatal(err)
	}

	got, err := s.getMessage(ctx, "u1", msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CardHidden {
		t.Fatalf("closed card must stay visible with closed tag, not hidden")
	}
	if got.CardAction != CardActionClosed {
		t.Fatalf("card_action = %q, want %q", got.CardAction, CardActionClosed)
	}
	if len(got.Actions) != 0 || got.PreparedAction != nil {
		t.Fatalf("closed card must clear actions and draft: actions=%+v pa=%+v", got.Actions, got.PreparedAction)
	}
	if !strings.Contains(got.StepNote, "Закрыто · ты ответил в чате") {
		t.Fatalf("unexpected step_note: %q", got.StepNote)
	}
	tags, err := s.ListCardTags(ctx, "u1", msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	hasClosed := false
	for _, tg := range tags {
		if tg.Tag == "closed" {
			hasClosed = true
		}
	}
	if !hasClosed {
		t.Fatalf("expected 'closed' tag on message, got %+v", tags)
	}
}

func TestEventLeadFlagsUserReplyAfterBotMessage(t *testing.T) {
	s, _, now, _ := setupDot(t)
	ctx := context.Background()
	evAt := mskAt(2026, 12, 11, 4, 4)
	replyAt := evAt.Add(45 * time.Second)
	*now = evAt.Add(20 * time.Minute)

	// User replied in the same thread 45s after the bot message.
	if _, err := s.d.DB.Exec(ctx, `INSERT INTO bus_events
		(seq, id, owner_id, org_id, type, source, connection, ext, fingerprint, at, received_at, actor, url, thread, ref, mine, facts, via, machine_id)
		VALUES (10, 'ev_reply', 'u1', '', 'chat.message', 'telegram-account', '', 'tg:-5080026710:1174683', 'fp_reply', ?, ?, 'me', '', 'tg:-5080026710', '', 1, '{}', '', '')`,
		store.Ms(replyAt), store.Ms(replyAt)); err != nil {
		t.Fatal(err)
	}

	run := WorkerRun{
		UserID:      "u1",
		TriggerKind: TriggerDelta,
		PromptContext: `{"eventId":"ev_bot","type":"chat.message","source":"telegram-account","thread":"tg:-5080026710","actor":"Helper Bot","at":"` +
			evAt.UTC().Format(time.RFC3339) + `","mine":false,"facts":{"bot":"true"}}`,
	}
	lead := s.eventLead(run, *now)
	if !strings.Contains(lead, "после этого сообщения человек сам уже написал в этом чате") {
		t.Fatalf("expected userRepliedAfterEvent notice in eventLead, got:\n%s", lead)
	}
}
