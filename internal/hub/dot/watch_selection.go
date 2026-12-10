package dot

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/sources"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

type watchSelectionTarget struct {
	Message  string `json:"message"`
	Question int    `json:"question"`
	ID       string `json:"id"`
}

type watchSelectionInput struct {
	Question int    `json:"question"`
	Label    string `json:"label"`
	Enabled  bool   `json:"enabled"`
	Custom   bool   `json:"custom,omitempty"`
	Remove   bool   `json:"remove,omitempty"`
}

func (s *Service) handleWatchChoice(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
	var input watchSelectionInput
	if err := readJSON(r, &input); err != nil {
		return err
	}
	msg, err := s.setWatchSelection(r.Context(), p.User.ID, r.PathValue("id"), input)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"message": msg})
	return nil
}

func (s *Service) editWatchQuestion(ctx context.Context, owner, id string, question int, edit func(store.Q, *WatchQuestion) error) (Message, error) {
	var message Message
	err := s.d.DB.TxRetry(ctx, func(tx store.Store) error {
		q := tx.Q()
		lock := ""
		if s.d.DB.Driver() == store.Postgres {
			lock = " FOR UPDATE"
		}
		m, err := scanMessage(q.QueryRow(ctx, "SELECT "+messageColumns+" FROM dot_messages WHERE id=? AND user_id=?"+lock, id, owner))
		if errors.Is(err, sql.ErrNoRows) {
			return httpx.New(http.StatusNotFound, "not_found", "Вопрос не найден")
		}
		if err != nil {
			return err
		}
		if m.caseRetired {
			return retiredCardError()
		}
		if m.Role != RoleDot || m.Result == nil || m.Result.Kind != "watch" || question < 0 || question >= len(m.Result.Ask) {
			return httpx.Invalid("question", "Вопрос не найден")
		}
		ask := &m.Result.Ask[question]
		// Before account IDs were stored with questions, the daily scout's verified inputs are the source of truth.
		if ask.Connection == "" && m.WorkerChatID != "" && ask.Name == "Лейкхаус" {
			var raw string
			if err := q.QueryRow(ctx, "SELECT prompt_context FROM dot_worker_runs WHERE user_id=? AND conversation_id=? AND trigger_kind=? ORDER BY created_at DESC LIMIT 1", owner, m.WorkerChatID, TriggerScout).Scan(&raw); err == nil {
				var target scoutTarget
				if json.Unmarshal([]byte(raw), &target) == nil {
					for _, account := range target.Daily {
						if account.Add && isLakehouseScout(account.Name) {
							ask.Connection, ask.Version = account.Connection, account.Version
							break
						}
					}
				}
			}
		}
		if err := edit(q, ask); err != nil {
			return err
		}
		data, err := json.Marshal(m.Result)
		if err != nil {
			return err
		}
		if _, err := q.Exec(ctx, "UPDATE dot_messages SET result_json=? WHERE id=? AND user_id=?", string(data), id, owner); err != nil {
			return err
		}
		message = m
		return nil
	})
	return message, err
}

func (s *Service) setWatchSelection(ctx context.Context, owner, id string, in watchSelectionInput) (Message, error) {
	label := strings.TrimSpace(in.Label)
	if s.d.Sources == nil || label == "" || utf8.RuneCountInString(label) > 2000 || strings.EqualFold(label, "Ни за чем") {
		return Message{}, httpx.Invalid("label", "Укажите, за чем следить")
	}
	var sourceChanged bool
	// What Metis is told is read before the transaction, not inside it.
	var requestContext string
	if in.Custom && in.Enabled {
		requestContext = s.scoutContextForReply(ctx, owner)
	}
	msg, err := s.editWatchQuestion(ctx, owner, id, in.Question, func(q store.Q, ask *WatchQuestion) error {
		var item *WatchSelection
		for i := range ask.Selections {
			if strings.EqualFold(ask.Selections[i].Label, label) {
				item = &ask.Selections[i]
				break
			}
		}
		if item == nil {
			if in.Remove {
				return nil
			}
			known := false
			for _, option := range ask.Options {
				if strings.EqualFold(option, label) {
					label, known = option, true
					break
				}
			}
			if !known && !in.Custom {
				return httpx.Invalid("label", "Такого варианта нет")
			}
			if !in.Enabled {
				return nil
			}
			ask.Selections = append(ask.Selections, WatchSelection{ID: newID("sw"), Label: label, Custom: !known})
			item = &ask.Selections[len(ask.Selections)-1]
		}
		if in.Remove && !item.Custom {
			return httpx.Invalid("remove", "Можно убрать только свой пункт")
		}
		wasRemoved, hadError := item.Removed, item.Error != ""
		item.Enabled, item.Removed, item.Error = in.Enabled && !in.Remove, in.Remove, ""
		if item.Custom {
			// A custom item is a request to Metis, never a recipe of one connection: Metis decides if it is a
			// routine, a trigger or a question, and answers in the feed under the person's own words.
			if !item.Enabled || item.RunID != "" || item.Request != "" && !wasRemoved && !hadError {
				return nil
			}
			return s.sendWatchRequest(ctx, q, owner, id, item, requestContext)
		}
		if ask.Connection == "" || ask.Version == 0 {
			return httpx.Invalid("question", "Подключение для этого вопроса недоступно")
		}
		if item.SourceID != "" {
			err := s.d.Sources.SetScoutSelectionEnabled(ctx, q, owner, ask.Connection, item.SourceID, item.Enabled)
			if errors.Is(err, sources.ErrScoutBudget) {
				return httpx.Invalid("enabled", "Достигнут лимит опросов")
			}
			sourceChanged = err == nil
			return err
		}
		if !item.Enabled {
			if item.RunID != "" {
				stopped, err := q.Exec(ctx, `UPDATE dot_worker_runs SET status=?, finished_at=?
					WHERE id=? AND user_id=? AND status=?`, RunSkipped, store.Ms(s.d.Now()), item.RunID, owner, RunQueued)
				if err != nil {
					return err
				}
				if n, err := stopped.RowsAffected(); err != nil {
					return err
				} else if n == 1 {
					item.RunID = ""
				}
			}
			return nil
		}
		if item.RunID != "" {
			var status string
			err := q.QueryRow(ctx, "SELECT status FROM dot_worker_runs WHERE id=? AND user_id=?", item.RunID, owner).Scan(&status)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if status == RunQueued || status == RunRunning {
				return nil
			}
		}
		target := scoutTarget{Connection: ask.Connection, Version: ask.Version,
			Hint:      fmt.Sprintf("Настрой ровно один опрос исключительно по выбранному пункту: %q. Проверь схему источника и аргументы читающего инструмента. Для SQL используй только читающий запрос с ограниченным результатом. Выводи строки с понятным полем title; используй id для новых сущностей, а для слежки за изменением значения оставь id пустым, чтобы опрос сравнивал снимки. Не подменяй запрос другой метрикой.", item.Label),
			Selection: &watchSelectionTarget{Message: id, Question: in.Question, ID: item.ID},
		}
		raw, err := json.Marshal(target)
		if err != nil {
			return err
		}
		run, err := s.queueRun(ctx, q, owner, TriggerScout, SourceExternal, "scout:choice:"+item.ID+":"+store.RandomBase32(8), "", string(raw))
		item.RunID = run.ID
		return err
	})
	if err != nil {
		return Message{}, err
	}
	if sourceChanged {
		s.d.Sources.RefreshScoutOwner(ctx, owner)
	}
	s.dispatchAsync()
	return msg, nil
}

// sendWatchRequest hands the person's own item to Metis as a message in the feed under the card, like any reply.
func (s *Service) sendWatchRequest(ctx context.Context, q store.Q, owner, card string, item *WatchSelection, state string) error {
	text := strings.TrimSpace(item.Label)
	user, err := s.appendMessage(ctx, q, Message{UserID: owner, Role: RoleUser, Body: text, ReplyTo: card, SourceKind: SourceOwn})
	if err != nil {
		return err
	}
	run, err := s.queueRun(ctx, q, owner, TriggerUserReply, SourceOwn, "reply:"+user.ID, "", customWatchContext(text, state, s.d.Now()))
	if err != nil {
		return err
	}
	item.RunID, item.Request, item.Note = run.ID, user.ID, ""
	return nil
}

// customWatchRules is what Metis is told about an item the person wrote in the «Можно следить» card.
const customWatchRules = `Это свой пункт из карточки «Можно следить»: просьба к тебе, а не рецепт опроса одного подключения. Реши сам, что это, и сделай:
- расписание, дайджест или отчёт («каждый понедельник», «по пятницам утром», «еженедельно») — создай регулярную задачу инструментом routine_create (или «harnessly routine create»), не cron и не /loop. Время по Москве: --cron в зоне МСК и --words словами человека. Если времена разные и один cron их не выражает (понедельник 19:00 и пятница 09:00), сделай по одной задаче на каждое время с одним брифом и названием вроде «Дайджест Тиксли — понедельник вечером». В --prompt положи полный бриф для агента, который не видит этот чат: что собрать и откуда, для кого и в каком формате, что считать «на что обратить внимание». Окружение у такой задачи полное: Лейкхаус, PostHog, Grafana, CRM, трекер, логи и остальные подключения через harnessly-hub, перечисли нужные источники по имени в каждом брифе. Для финансовых и технических или продуктовых показателей укажи точное имя подключения Lakehouse для финансов и отдельно хотя бы один профильный источник (например, Grafana для надёжности или PostHog для продукта); подключения сам не проверяй и не спрашивай, что подключено: агент задачи откроет их сам. Если человек написал «для бизнес-руководителя, не технический» — пиши простым языком, цифры с «что это значит» и «куда смотреть». Канал: notice, если человек не назвал другой.
- ожидание события («скажи, когда придёт…», «следи за…») — триггер через trigger_add (draft, если нет готового пресета) или ожидание Дота; в подключении, которое просто хранит данные (Лейкхаус), событий нет, там расписание и запрос, а не триггер.
- если по тексту нельзя понять, расписание это или событие, или не хватает главного (когда, что именно) — задай один короткий уточняющий вопрос в этом треде и ничего не создавай.
Работу делает раннер, а не чат: у наблюдателя действие agent всегда с to: "dot", у регулярной задачи context new. Весь контекст (id, адреса, что разрешил человек, что сделать и как проверить) клади в саму задачу.
Не отвечай «не удалось подобрать опрос» и не превращай текст в опрос одного подключения. В ответе, одной-двумя строками без служебных слов: что создал (название), когда сработает в словах и куда придёт результат. Не ставь --outcome quiet: человек ждёт ответ.`

func customWatchContext(text, state string, now time.Time) string {
	msk := now.UTC().In(time.FixedZone("MSK", 3*3600)).Format("2006-01-02 15:04")
	return customWatchMarker + text + "\n\n" + customWatchRules + "\nСейчас по Москве: " + msk + "\nСостояние источников и ожиданий в хабе:\n" + state
}

// customWatchMarker opens a run's context when it carries a card item, so its report can close that item.
const customWatchMarker = "Свой пункт карточки слежки:\n"

func (s *Service) finishWatchSelection(ctx context.Context, run WorkerRun, target scoutTarget, rep WorkerReport) (*Message, error) {
	pick := target.Selection
	var source, problem string
	var report struct {
		Choices []sources.ScoutChoice `json:"choices"`
	}
	body := rep.scoutBody
	if body == "" {
		body = rep.StepNote
	}
	if rep.Error == "" && json.Unmarshal([]byte(body), &report) == nil && len(report.Choices) == 1 {
		made, err := s.d.Sources.DraftScoutSelection(ctx, run.UserID, target.Connection, target.Version, report.Choices[0], pick.ID)
		if err == nil && len(made) == 1 {
			source = made[0].ID
		}
	}
	if source == "" {
		problem = "Не удалось подобрать проверенный опрос. Сними отметку и попробуй снова."
	}
	var enabled bool
	msg, err := s.editWatchQuestion(ctx, run.UserID, pick.Message, pick.Question, func(q store.Q, ask *WatchQuestion) error {
		for i := range ask.Selections {
			item := &ask.Selections[i]
			if item.ID != pick.ID || item.RunID != run.ID {
				continue
			}
			item.SourceID, item.RunID, item.Error = source, "", problem
			if source == "" {
				item.Enabled = false
			}
			if source != "" && item.Enabled {
				if err := s.d.Sources.SetScoutSelectionEnabled(ctx, q, run.UserID, target.Connection, source, true); err != nil {
					if !errors.Is(err, sources.ErrScoutBudget) {
						return err
					}
					item.Enabled = false
					item.Error = "Достигнут лимит опросов."
				} else {
					enabled = true
				}
			}
			return nil
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if enabled {
		s.d.Sources.RefreshScoutOwner(ctx, run.UserID)
	}
	return &msg, nil
}

// A machine can fail before delivering a report. Expose that terminal state with the question rather than
// leaving its checkbox in a permanent configuring state. Turning it on again queues a fresh draft.
func (s *Service) showWatchSelectionFailures(ctx context.Context, owner string, messages []Message) error {
	items := map[string]*WatchSelection{}
	args := []any{owner, RunFailed, RunSkipped}
	for _, message := range messages {
		if message.Result == nil || message.Result.Kind != "watch" {
			continue
		}
		for _, ask := range message.Result.Ask {
			for i := range ask.Selections {
				item := &ask.Selections[i]
				if item.RunID != "" && item.Enabled && !item.Removed {
					if _, seen := items[item.RunID]; !seen {
						args = append(args, item.RunID)
					}
					items[item.RunID] = item
				}
			}
		}
	}
	if len(items) == 0 {
		return nil
	}
	params := strings.TrimSuffix(strings.Repeat("?,", len(items)), ",")
	rows, err := s.d.DB.Query(ctx, `SELECT id FROM dot_worker_runs WHERE user_id=? AND status IN (?,?) AND id IN (`+params+`)`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		item := items[id]
		item.Enabled, item.RunID, item.Error = false, "", "Не удалось настроить опрос. Попробуй снова."
	}
	return rows.Err()
}
