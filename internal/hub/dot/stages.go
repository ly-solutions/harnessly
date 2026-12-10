package dot

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Metis sorts first and works second (docs/hub/metis-two-steps.md). The sorting step is the cheap run of an
// event (haiku): does it matter, who waits, can Metis help, its importance with why. Only an event it rates at
// WorkStepFloor or above gets the work step: the same event again on a stronger model with the whole environment of
// the chat, looking for context and links in other chats, the lakehouse, the tracker and memory (the reference: an
// own message about «Цветы для Элджернона» answered from two other chats, РАМТ). The work step rewrites the sorting's
// message, so the feed keeps one item per event, and the sorting's text stays when the work step fails.

// WorkStepFloor is the importance from which a sorted event gets the work step.
const WorkStepFloor = 4

func workStage(run WorkerRun) bool {
	var e BusDeltaContext
	return json.Unmarshal([]byte(run.PromptContext), &e) == nil && e.Stage == "work"
}

// sortedMessage is the id of the message a run rewrites: the sorting's for a work step, the live run's card for a run
// that joined it; "" for any other run.
func sortedMessage(run WorkerRun) string {
	var e BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Stage != "work" && e.Joined == "" {
		return ""
	}
	return e.Sorted
}

// queueWorkStep queues the work step of a sorted event whose message rates at the user's configured floor or more.
func (s *Service) queueWorkStep(ctx context.Context, run WorkerRun, db store.Q, msg Message, floor int) error {
	if run.TriggerKind != TriggerDelta || run.SafetyMode != SafetyReadOnlyDraft || msg.Importance < floor || msg.ID == "" {
		return nil
	}
	var e BusDeltaContext
	if json.Unmarshal([]byte(run.PromptContext), &e) != nil || e.Stage != "" {
		return nil
	}
	e.SortedVersion = msg.CaseVersion
	e.Stage, e.Sorted = "work", msg.ID
	e.Sorting = clip(fmt.Sprintf("важность %d: %s. %s", msg.Importance, msg.ImportanceWhy, msg.Body), 1200)
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if child, err := s.queueRun(ctx, db, run.UserID, TriggerDelta, run.SourceKind, run.DedupeKey+":work", run.WatchItemID, string(raw)); err != nil {
		return err
	} else if run.RecoverAt > 0 {
		_, err = db.Exec(ctx, `UPDATE dot_worker_runs SET recover_at=? WHERE id=? AND status='queued'`, run.RecoverAt, child.ID)
		return err
	}
	return nil
}

// rewriteSorted puts the work step's text, card and buttons on the sorting's message.
func (s *Service) rewriteSorted(ctx context.Context, m Message) error {
	return rewriteSorted(ctx, s.d.DB, m)
}
func rewriteSorted(ctx context.Context, q store.Q, m Message) error {
	att, _ := json.Marshal(m.Attachment)
	if m.Attachment == nil {
		att = []byte("null")
	}
	acts, _ := json.Marshal(m.Actions)
	res, _ := json.Marshal(m.Result)
	if m.Result == nil {
		res = []byte("")
	}
	prepJSON := ""
	if m.PreparedAction != nil {
		if pb, err := json.Marshal(m.PreparedAction); err == nil {
			prepJSON = string(pb)
		}
	}
	cardHidden := 0
	if m.CardHidden {
		cardHidden = 1
	}
	r, err := q.Exec(ctx, `UPDATE dot_messages SET body = ?, step_note = ?, attachment_json = ?, actions_json = ?,
		result_json = ?, importance = ?, importance_why = ?, area = ?, watch_item_id = CASE WHEN ? <> '' THEN ? ELSE watch_item_id END,
		worker_chat_id = ?, worker_machine_id = ?, card_hidden = ?, card_action = ?, prepared_action_json = ?
		WHERE id = ? AND user_id = ?`,
		m.Body, m.StepNote, string(att), string(acts), string(res), m.Importance, m.ImportanceWhy, m.Area,
		m.WatchItemID, m.WatchItemID, m.WorkerChatID, m.WorkerMachineID, cardHidden, m.CardAction, prepJSON, m.ID, m.UserID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fmt.Errorf("sorted message %s is gone", m.ID)
	}
	return nil
}

// stagePrompt is what the run is told of its step. Domain-specific preferences (e.g. auto-investigating complaints
// or custom draft tone) come from the person's own dot_rules rather than being hardcoded here.
func stagePrompt(run WorkerRun, floor int) string {
	if floor < 1 || floor > 5 {
		floor = WorkStepFloor
	}
	var e BusDeltaContext
	if run.TriggerKind != TriggerDelta || json.Unmarshal([]byte(run.PromptContext), &e) != nil {
		return ""
	}
	if e.Stage == "work" {
		return "Это шаг работы: сортировка уже решила, что событие важно (" + strings.TrimSpace(e.Sorting) + "). " +
			"Сначала назови открытый вопрос/выбор и проверь, что можно узнать самому, не перекладывая поиск на человека. Связывай каждую сумму, дату и обещание с тем вариантом и участником, о которых говорит источник. Не вычисляй неизвестные сборы и не обещай чужое решение. Не раскрывай частные данные во внешнем поиске. Не поручай человеку проверку и починку: это твоя работа, ему — вывод и решение, которое не принять без него. Не бронируй, не пиши людям и не запускай разработку. Если источник недоступен ([SIGNIN]), честно назови пробел — не пиши «в календаре пусто» или «слот свободен». " +
			"Ресёрч в сторону и снятие трения (2nd-Order Friction Removal): не ограничивайся одним чатом — проверь соседние чаты Telegram, почту, Drive, календарь, открытые/спящие дела (тренировки, теннис, поездки), память и веб, чтобы самому закрыть пробелы (какой документ нужен к сроку, какой слот лучше стыкуется с вечером, схема пересадки, ссылка на форму/тикет). Не пиши ленивый черновик с вопросом «что надо подать?» или «выбери сам, я подстроюсь», если ответ можно найти или вывести. " +
			"Последняя миля (явный CTA): если нужен ответ в Telegram, заявка, тикет или шаг — заполни в слое case объект preparedAction (kind, channel, recipient, summary, draftBody, payload:{\"chatId\":\"...\"}, riskLevel, requiresConfirm:true), чтобы в карточке была кнопка подтверждения и отправки в 1–2 клика. " +
			"Если событие требует проверки фактов — сверь конкретную сущность по доступным источникам и вынеси итог проверки прямо в --summary. " +
			"Итог заменит сообщение сортировки: что изменилось, что ты сам проверил в сторону, конкретная рекомендация и чей следующий шаг. Если ход не за человеком — укажи, кого ждём; если старый призыв устарел — передай cardAction=hide или replace_with_outcome."
	}
	return fmt.Sprintf(sortingStep, floor)
}

// sortingStep is the sorting of one message: each message on its own, its importance judged against the
// person, the context found by the agent at the depth the message needs, and the result as layers.
const sortingStep = `Это шаг сортировки ОДНОГО сообщения: каждое событие разбирается само, пакетов нет. Хаб пропустил его по сигналам потенциальной важности в тексте — facts.signals: time (срок, дата, «завтра в 15:00»), cta (просьба, призыв), question, decision, change («перенесли»), problem («упал»), dependency («ждём твоего согласования»), attention («срочно»), cancellation, warning, commitment, proposal, constraint, newinfo; личка, упоминание и свои сообщения проходят всегда. Сигнал — повод посмотреть, а не важность.
Важность определяй относительно человека: его задач, дел (блок дел выше), проектов, ответственности и отношений с отправителем. Контекст добирай сам, глубину выбирай по ситуации:
- прочитай сообщение по ref и предыдущие сообщения его чата: начни с 20 (messages chat=… limit=20); если сообщение опирается на то, чего нет в прочитанном («это», «как договорились», ответ на старое, имя или тема без объяснения), читай дальше назад (before=<id самого раннего прочитанного>), пока не найдёшь начало темы — хоть сотню сообщений;
- если в сообщении есть конкретное — ключ задачи, имя, номер заказа, проект, предмет — найди его: дело в блоке дел, harnessly issue КЛЮЧ, поиск по другим чатам (search q=…), память, трекер; так сообщение связывается с делом по смыслу, а не по времени прихода;
- болтовня без связи с человеком, его делами и людьми видна сразу: глубже не читай, закрывай тихо, если персональные правила человека не требуют иного.
Дело определяет общая цель человека, не последняя тема чата. Этапы одной цели привязывай к тому же делу; возможные даты — отдельные окна, не дедлайны. В группе проверь адресата по reply и последним ответам. Вопрос другому человеку — не задача пользователя. Если это меняет решение, проверь конкретное Telegram-сообщение через read message: inboxRead относится к входящим пользователя, отсутствие поля означает неизвестно. Если источник уже прочитан и новых последствий нет, либо версия повторяет известное — unchanged, без новой карточки. Неудачный поиск ответа сам по себе не новость: не проси проверить тот же чат. Для открытого вопроса проверь и более поздние ответы. Если ответ пришёл, закрой ожидание; если ответ уже прочитан и новых последствий нет, закрой этот вопрос тихо, не оставляй старый призыв. Не путай чужую отметку прочтения с прочтением пользователя. Если есть открытый выбор и дешёвая проверка реально может изменить решение, назови эту проверку в why для рабочего шага. Не повышай важность только ради запуска.
Итог передай слоями в --layers (JSON). Каждый пункт: text и оценки confidence (уверен ли, что это так), novelty (ново ли для человека и Метиса), relevance (касается ли его задач, дел, людей) от 0 до 1:
{"signals":["time"],"context":"что прочитал: чат 20 сообщений, дело «Учёба»","action":[{"text":"Сдать дз4","kind":"task|question|commitment",…оценки}],"temporal":[{"text":"дз4 Software Engineering 1","kind":"deadline|event|reminder","due":"2026-12-06T20:59:00Z",…оценки}],"knowledge":[{"text":"…","kind":"fact|entity|relation|preference","case":"dw_… или название дела",…оценки}],"state":[{"text":"Решили отказаться от PostgreSQL в пользу ClickHouse","kind":"decision|change|risk|blocker","case":"dw_… или название дела",…оценки}],"attention":{"importance":1-5,"urgency":"now|today|days|week|later|none","reply":true|false,…оценки}}
Пустые слои опускай, attention нужен всегда. Пункты state и knowledge хаб запишет в их дело (case: id из блока дел или название; нет такого — хаб заведёт): решение, изменение, риск или факт без срока и просьбы обновляет дело и закрывается тихо (--outcome quiet), без карточки, если внимания человека не требует. Срок меньше 48 часов, который касается человека (учёба, личное, работа), — пункт ленты с одним действием (--area life для учёбы и личного, work для работы), кто бы его ни прислал, хоть бот; срок позже — тихо, он останется в слое temporal.
Не дели сообщение на «пакет»: перед тобой одно событие. При важности %d и выше хаб запустит шаг работы с черновиками и полным поиском — здесь только разбор.`

// withStage puts the step's text into the structured stage slot (before Step 1 if present, else prepended cleanly
// so it never silently drops when prompt copy evolves).
func withStage(prompt, stage string) string {
	if stage == "" {
		return prompt
	}
	const anchor = "Шаг 1 (ОБЯЗАТЕЛЬНО): сверь реальность."
	if strings.Contains(prompt, anchor) {
		return strings.Replace(prompt, anchor, stage+"\n"+anchor, 1)
	}
	return stage + "\n" + prompt
}

// SortingPrompt is the prompt of a read-only delta's sorting as the hub starts it, with the step and the checked feed
// report: evals render the real one (internal/agenteval, dot_prompt sorting).
func (s *Service) SortingPrompt(run WorkerRun, now time.Time, watchBlock string) string {
	return beforeRules(withStage(s.RenderWorkerPrompt(run, now, watchBlock), stagePrompt(run, WorkStepFloor)), feedReportInstructions)
}
