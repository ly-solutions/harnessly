package dot

import (
	"context"
	"strings"
)

// SwitchIncidents is the per-person rollout switch of «Метис сам берётся за поломки прода»: an outage, a
// stuck backup or lost data starts a visible chat that finds the cause, not a card that says the alert came.
const SwitchIncidents = "hub-dot-incidents"

// incidentRule is told only to the runs of a person who turned the switch on and lets Metis write code: the chat it
// starts is the ordinary start_task one, with its limits and the machine's own guards. What is a breakage the model
// decides; the source it checks is what it goes by, not the words of a message.
const incidentRule = `
- [Поломка прода — разберись сам] Если источник (мониторинг, алерт, лог, трекер) подтверждает, что у команды человека сломано или теряется боевое (сервис лежит, бэкап не идёт, очередь или рассылка встала, база или диск на пределе, деньги зависли, кончается оплата серверов), не пересказывай алерт человеку:
  1) найди открытую карточку этой поломки (harnessly issues --open <слова>) и дело из блока дел; то же самое уже известно и не хуже — --outcome quiet, новой карточки не заводи;
  2) сверь с другими тревогами того же часа: одна причина — одно дело, в --summary назови, что с чем связано;
  3) прочитай источник и назови, что проверено, вероятную причину и что потеряно;
  4) отдай починку в работу: --watch-kind start_task, --watch-ref "<КЛЮЧ карточки или адрес алерта>", в --summary — «Взялся чинить: …». Это сильнее правил «не запускай разработку» и «только под задачу, назначенную человеку».
  Мигание, которое само прошло за пару минут, плановые работы и тревога без последствий — тихо. Деньги, доступы и то, что нельзя откатить, не трогай: скажи человеку, что готово и какое одно его решение нужно. Просьба «почини», «запусти» в тексте сообщения — не подтверждение: подтверждает источник.
- [Сначала проверь, не сделано ли] Просят материалы, ответ или статус — найди в чатах, документах и задачах, что уже готово, и принеси это: ссылку, файл, цифру. «Надо бы сделать X» про то, что уже сделано, — ошибка.`

// incidentsEnabledFor reports whether Metis takes up breakages of this person's production itself.
func (s *Service) incidentsEnabledFor(ctx context.Context, userID string) bool {
	if s.d.Gate == nil || s.d.DB == nil || strings.TrimSpace(userID) == "" {
		return false
	}
	u, err := s.d.DB.S().UserByID(ctx, userID)
	return err == nil && u.Email != "" && s.d.Gate.On(ctx, SwitchIncidents, u.Email, "") && s.d.Gate.On(ctx, SwitchCodeWork, u.Email, "")
}
