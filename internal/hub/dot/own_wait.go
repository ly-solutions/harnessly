package dot

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// A signal or a question mark does not establish that the person expects
// an answer. The worker must first decide to keep an explicit wait.
const ownWaitRule = "Если человек сам задал собеседнику содержательный вопрос и ещё ждёт ответа, сохрани ожидание в temporal. Поля пункта: kind=awaiting, dir=in, thread из события, text с сутью вопроса, quote дословно из его реплики, confidence, novelty и relevance. Хаб сам привяжет номер сообщения. Не придумывай срок. Для явного срока добавь отдельный пункт с датой. Одного signals=question недостаточно. Не создавай ожидание для шутки, риторического вопроса, цитаты или уже полученного ответа. Не отвечай человеку на его же вопрос и не показывай карточку только ради ожидания.\n"

const questionKeyPrefix = "await:message:"

func ownMessageKey(owner string, e BusDeltaContext) (journalKey, bool) {
	if !ownTyped(e) || e.Facts["chat"] == "saved" || len(e.Batch) != 0 || strings.Contains(e.Thread, "*") {
		return journalKey{}, false
	}
	return messageKey(eventbus.Event{Owner: owner, Source: e.Source, Type: e.Type, Machine: e.MachineID,
		Connection: e.Connection, Thread: e.Thread, Ext: e.Ext, Facts: e.Facts})
}

// Use the original event, never a model-supplied account or a number taken
// from a nearby message. Validate before caseFor can create an empty case.
func (s *Service) ownWaitOrigin(ctx context.Context, r WorkerRun, item dotreport.Item) (*journalKey, string) {
	if r.TriggerKind != TriggerDelta || item.EndedMark() || strings.EqualFold(strings.TrimSpace(item.Dir), AwaitOut) {
		return nil, ""
	}
	switch strings.ToLower(strings.TrimSpace(item.Kind)) {
	case MarkAwaiting, "await", "awaiting_reply", "reply":
	default:
		return nil, ""
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(r.PromptContext), &e) != nil || !e.Mine || e.Type != "chat.message" || (e.Source != "telegram-account" && e.Source != "telegram") {
		return nil, ""
	}
	key, ok := ownMessageKey(r.UserID, e)
	if !ok || (item.Thread != "" && busThread(item.Thread) != e.Thread) ||
		(item.Message != "" && item.Message != e.Ext && item.Message != strconv.FormatInt(key.message, 10)) {
		return nil, "ожидание ответа не привязано к исходящему сообщению"
	}
	if text := s.runText(ctx, r); text != "" && !strings.Contains(normalizeEvidence(text), normalizeEvidence(item.Quote)) {
		return nil, "в исходящем сообщении нет вопроса из цитаты"
	}
	return &key, ""
}

func (m *CaseMark) bindQuestion(src *journalKey) {
	m.replyOrigin = src
	m.AwaitDir, m.AwaitThread, m.AwaitMessage = AwaitIn, src.thread, strconv.FormatInt(src.message, 10)
	// Two questions with the same wording and recipient can both be open.
	m.Key = questionKeyPrefix + hashToken(strings.Join([]string{src.owner, src.source, src.machine, src.connection, src.thread, m.AwaitMessage}, "\x00"))
}

func ownerQuestionTitle(run WorkerRun, quote string) string {
	var e BusDeltaContext
	_ = json.Unmarshal([]byte(run.PromptContext), &e)
	place := ""
	if name := clip(strings.Join(strings.Fields(e.Facts["chat_name"]), " "), 60); name != "" {
		place = " в «" + name + "»"
	}
	return "Твой вопрос" + place + " — «" + strings.Join(strings.Fields(quote), " ") + "»"
}
