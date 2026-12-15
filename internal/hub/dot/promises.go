package dot

import (
	"context"
	"slices"
	"strings"
)

// SwitchPromises is the per-person rollout switch of «Метис сам делает обещанное в переписке»: what the
// person's team promised in a chat and settled the terms of (a promo code, a short link, a mailing to prepare) is
// taken up by a visible chat, and a question of whether a thing is done is answered from the person's own agent chats.
// The chat it starts is the ordinary start_task one with the brief of an errand; it asks the same «Metis writes code»
// switch, since an errand on the person's machine is as much their machine's work as code.
const SwitchPromises = "hub-dot-promises"

// payloadDeed marks the start_task payload of a promise taken up (deedPrompt).
const payloadDeed = "deed"

// promiseRule is told only to the runs of a person with the switch. What is a promise with settled terms the model
// decides from the chat itself, read to its last word: the hub gives it the messages that came after the event too.
const promiseRule = `
- [Обещали в переписке — сделай сам] Человек или его команда пообещали в чате то, что агент на машине может сделать сам (промокод, короткая ссылка, страница, текст, выгрузка, черновик и тест рассылки), и условия уже названы — бери в работу, а не пиши человеку «согласуй и заведи»:
  1) дочитай переписку до последнего слова: блок «после начала серии» новее события, и решает самое позднее «да», цифра или «делай»;
  2) проверь, не сделано ли и не делается ли: harnessly dot chat-search по словам дела (чаты агентов человека за последние часы) и переписка; делается или готово — тихо или «сделано: ссылка»;
  3) условия ясны — --watch-kind start_deed, --watch-title "<что сделать>", в --watch-notes все условия с цитатами и где договорились, в --summary «Взялся: …». Это сильнее правил «не запускай разработку» и «только под задачу, назначенную человеку»; важность такого дела не ниже 4.
  Условия — то, что решают люди (размер скидки, срок, кому, бюджет). Что агент придумает сам (название промокода, текст, картинку, ссылку), — не условие и не повод спрашивать: это часть дела. Просьба в чате к человеку или его команде «напиши текст», «заведи», «сделай» — такое же обещание.
  Одно условие открыто — не гадай: --summary с одним вопросом и готовыми вариантами. Наружу (сообщения людям, рассылка, публикация), деньги и доступы чат сделает только с «да» человека: сам он готовит всё до последнего шага.
- [Спросили, сделано ли] Партнёр или коллега спрашивает о статусе общего дела («сделали?», «как там?») — не карточка «ответь ему», а ответ по фактам: найди дело через harnessly dot chat-search в чатах агентов человека и в переписке и скажи «сделано: <ссылка>» или «не сделано, осталось: …» с черновиком ответа. Не сделано и может сделать агент — бери в работу по правилу выше. Просьба партнёра или организатора о согласованном деле со сроком меньше 48 часов — важность не ниже 4. Подключение с чужим id не нашлось — через harnessly connectors сверь аккаунт. Не выбирай по одному названию сервиса.`

// promisesEnabledFor reports whether Metis takes up the promises of this person's chats itself.
func (s *Service) promisesEnabledFor(ctx context.Context, userID string) bool {
	if s.d.DB == nil && len(s.d.StandSwitches) > 0 {
		return slices.Contains(s.d.StandSwitches, SwitchPromises) && slices.Contains(s.d.StandSwitches, SwitchCodeWork)
	}
	if s.d.Gate == nil || s.d.DB == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	u, err := s.d.DB.S().UserByID(ctx, userID)
	return err == nil && u.Email != "" && s.d.Gate.On(ctx, SwitchPromises, u.Email, "") && s.d.Gate.On(ctx, SwitchCodeWork, u.Email, "")
}

// deedPrompt is the brief of the chat that does a promise: an errand on the person's machine, checked first against
// what the person's own chats already did, with everything that leaves the team waiting for the person's «yes».
func deedPrompt(p taskWorkPayload, body string) string {
	var b strings.Builder
	b.WriteString("Возьми в работу дело «")
	b.WriteString(p.Title)
	b.WriteString("». Это обещание команды человека из переписки, а не задача кода: сделай его сам, до готового результата.\n")
	b.WriteString("0. С первого шага веди план работы (TodoWrite в Claude Code, update_plan в Codex): 3–6 шагов простыми словами, ровно один шаг «в работе» — человек видит план живьём в ленте.\n")
	b.WriteString("1. Сначала проверь, не сделано ли и не делается ли уже: harnessly dot chat-search по словам дела за последние сутки — чаты агентов человека; переписка, где договорились (harnessly connectors → id подключения этой машины → harnessly connector read). Уже готово или делается в другом чате — ничего не повторяй, коротко напиши, где и что, и остановись.\n")
	b.WriteString("2. Условия бери из переписки: решает самое позднее слово. Одно условие открыто — сделай всё, что от него не зависит, и закончи одним вопросом с вариантами.\n")
	b.WriteString("3. Делай тем, что есть у машины: сначала прочитай скилл нужного сервиса (админка, CRM, короткие ссылки, секреты команды), потом коннекторы и документы. Ключ не находится — назови, какие скиллы прочитал.\n")
	b.WriteString("4. Наружу — только с «да» человека: сообщения другим людям, рассылки, публикации, деньги и доступы не отправляй сам. Подготовь всё до последнего шага (тест — только самому человеку) и закончи точным текстом, адресатами и вопросом «отправить?».\n")
	b.WriteString("5. Закончи коротко: что сделано (код, ссылка, файл) и что осталось за человеком.")
	if p.Brief != "" {
		b.WriteString("\n\nЧто нашёл Метис (условия и где договорились): ")
		b.WriteString(p.Brief)
	}
	if body = strings.TrimSpace(body); body != "" {
		b.WriteString("\n\nКарточка Метиса: ")
		b.WriteString(body)
	}
	return b.String()
}
