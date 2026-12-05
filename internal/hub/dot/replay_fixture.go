package dot

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

type syntheticEvent struct {
	typ, source, text, media string
	expect                   ReplayExpectation
}

// syntheticDay is a versioned regression fixture with wholly invented identities and content.
// The dominant traffic is chatter; the low-volume sources and several meaningful mentions
// deliberately cover contrasting decisions, expected entities and cards.
func syntheticDay(owner string, from, to time.Time) ([]eventbus.Event, map[string]ReplayExpectation) {
	duplicate := ReplayExpectation{Filter: "skipped_duplicate"}
	quiet := ReplayExpectation{Filter: "passed"}
	show := func(ref, parent, widget, text string) ReplayExpectation {
		return ReplayExpectation{Filter: "passed", Show: true, Case: ref, Parent: parent, Widget: widget, Text: text}
	}
	edge := []syntheticEvent{
		{"chat.message", "telegram-account", "да", "", quiet},
		{"chat.message", "telegram-account", "глянь 👀", "", quiet},
		{"chat.message", "telegram-account", "Sure, ещё один «идеальный» релиз (сарказм)", "", quiet},
		{"chat.message", "telegram-account", "Forward: старый дедлайн прошлого месяца. Для справки.", "", quiet},
		{"chat.message", "telegram-account", "Из длинного треда: подтвердили окно переноса PL-204, до 16:00 ждут ответ.", "", show("PL-204", "", "message", "окно")},
		{"chat.message", "telegram-account", "Голосовое: др у Кая, давай встретимся сегодня вечером", "voice", quiet},
		{"chat.message", "telegram-account", "Фото пустой переговорной без комментария", "photo", quiet},
		{"chat.message", "telegram-account", "Видеокружок: показали, что оборудование приехало", "round_video", quiet},
		{"chat.message", "telegram-account", "перенисли встречю на 17:00, глянь калиндарь", "", show("", "", "meeting", "17:00")},
		{"chat.message", "telegram-account", "Can you review PL-205 before lunch? Контекст — правка импорта.", "", show("PL-205", "PL-200", "issue", "PL-205")},
		{"issue.assigned", "youtrack", "PL-211: назначили исправление импорта. Родитель PL-200.", "", show("PL-211", "PL-200", "issue", "PL-211")},
		{"issue.updated", "youtrack", "PL-208 уже закрыта с результатом Done", "", quiet},
		{"issue.updated", "youtrack", "PL-212 заблокирована открытой PL-211", "", quiet},
		{"feed.item", "mcp:crm", "Новая задача по вымышленной сделке: попросить уточнить этап к пятнице.", "", show("", "", "deal", "пятниц")},
		{"feed.item", "mcp:crm", "Дубликат закрытой задачи о тестовой сделке.", "", quiet},
		{"entity.changed", "mcp:radar", "Условный сервис: доля ошибок выросла после выката, ударило по оплатам.", "", show("", "", "alert", "ошиб")},
		{"feed.item", "mcp:grafana", "Задержка тестового сервиса превысила порог и продолжает расти.", "", show("", "", "metric", "задерж")},
		{"feed.item", "mcp:grafana", "Информационный алерт: тестовый график в пределах нормы.", "", quiet},
		{"mail.received", "imap", "Прислали запрошенный договор и таблицу бюджета. До 14:00 нужен ответ.", "", show("", "", "files", "договор")},
		{"mail.received", "imap", "Маркетинговая рассылка без адресного запроса.", "", quiet},
		{"calendar.updated", "calendar", "Синк по импорту перенесён на 15:10. В письме две темы подготовки.", "", show("", "", "meeting", "15:10")},
		{"calendar.updated", "calendar", "Сняли прошлое событие, никаких срочных изменений.", "", quiet},
		{"file.created", "drive", "Готовы тестовые фото и короткий ролик для обзора.", "photo", show("", "", "media", "ролик")},
		{"webhook.received", "gitlab", "Обычный успешный CI без запроса.", "", ReplayExpectation{Filter: "skipped_webhook_noise"}},
	}
	groupMessages := []string{"ок", "спс, увидел", "да, синканёмся", "lgтм, только это было в прошлом спринте", "кто вообще это придумал 🙃", "forwarded from another room FYI", "не переживай, уже сделали", "соседний тред длинный: ответили, ушли на обед, вернулись, обсуждение закрыли"}
	const groupCount = 216
	n := groupCount + len(edge)
	events := make([]eventbus.Event, 0, n)
	expected := make(map[string]ReplayExpectation, n)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("synthetic-%03d", i)
		at := from.Add(time.Duration(i) * ((to.Sub(from)) / time.Duration(n)))
		e := eventbus.Event{V: eventbus.Version, ID: id, Owner: owner, Thread: id, Ext: id, At: at, Received: at, Visibility: eventbus.VisPerson,
			Actor: fmt.Sprintf("Участник %d", i%19+1), Facts: map[string]string{}, Via: []string{eventbus.ViaSDK}}
		if i < groupCount {
			e.Type, e.Source = "chat.message", "telegram-account"
			e.Facts["chat"], e.Facts["text"] = "group", groupMessages[i%len(groupMessages)]
			if i%13 == 0 {
				e.Facts["media"] = "photo"
			} else if i%17 == 0 {
				e.Facts["media"] = "voice"
			}
			// Several group threads go through bursts on a typical day. The shared cooldown
			// folds the follow-ups without discarding the fact that they occurred.
			room, pos := i/72, i%72
			e.Thread = fmt.Sprintf("synthetic-room-%d", room)
			e.At = from.Add(time.Duration(room)*to.Sub(from)/3 +
				time.Duration(pos)*min(10*time.Minute, to.Sub(from)/4)/72)
			e.Received = e.At
			expected[id] = duplicate
			if pos == 0 {
				expected[id] = quiet
			}
		} else {
			j := i - groupCount
			x := edge[j]
			e.At = from.Add(time.Duration(2*j+1) * (to.Sub(from) / time.Duration(2*len(edge))))
			e.Received = e.At
			e.Type, e.Source = x.typ, x.source
			e.Facts["summary"], e.Facts["media"] = x.text, x.media
			if x.expect.Case != "" {
				e.Ext = x.expect.Case
			}
			if x.expect.Parent != "" {
				e.Facts["parent"] = x.expect.Parent
			}
			if strings.Contains(x.text, "успешный CI") {
				e.Facts["kind"] = "ci.passed"
			}
			expected[id] = x.expect
		}
		events = append(events, e)
	}
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.Before(events[j].At) })
	return events, expected
}
