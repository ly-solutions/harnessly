package dot

import (
	"fmt"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/eventbus"
)

// realDataset is what a person said about a week of real events: each entry retells one with invented names
// and numbers, so the decision is theirs and the content is not.
const realDataset = "synthetic:real-v1"

func realWeek(owner string, from, to time.Time) ([]eventbus.Event, map[string]ReplayExpectation) {
	quiet := ReplayExpectation{Filter: "passed"}
	show := func(importance int) ReplayExpectation {
		return ReplayExpectation{Filter: "passed", Show: true, MinImportance: importance}
	}
	const alerts, chat = "Тревоги площадки", "telegram-account"
	week := []struct {
		actor, chat, text string
		mine              bool
		expect            ReplayExpectation
	}{
		{alerts, "group", "FIRING: денег у хостинга меньше чем на 7 дней, остаток 4 100 ₽, списание раз в сутки.", false, show(4)},
		{alerts, "group", "FIRING: копия базы заказов не делалась 8 дней, копия базы входа — 33 часа.", false, show(4)},
		{alerts, "group", "FIRING: рассылка бота стоит 40 минут, в очереди 1 900 писем, обработчик не читает очередь.", false, show(4)},
		{alerts, "group", "FIRING: у брокера очередей два нечистых переизбрания лидера за час, часть сообщений могла потеряться.", false, show(4)},
		{"Марк Опалов", "private", "У меня ничего не открывается, сайт сломался! Люди пишут, что не могут купить билет", false, show(5)},
		{"Вера Лист", "private", "Привет! Завтра сдаём материалы по лагерю, ждём от тебя презентацию и фото, скинешь?", false, show(4)},
		{"Глеб Норд", "private", "Почему на вывод доступно 161 тысяча, хотя продаж на 165? Где остальные деньги?", false, show(4)},
		{"Глеб Норд", "private", "Отправил рассылку по базе, а её никто не получил. Она вообще ушла?", false, show(4)},
		{"Глеб Норд", "private", "Не получается авторизовать коннектор, пишет ошибку после входа. Это у вас баг?", false, show(4)},
		{"Илья Сомов", "private", "Спаси меня пожалуйста, через час встреча, а доступа к стенду нет", false, show(4)},
		{"Учёт возвратов", "group", "Сводка: 8 возвратов висят в обработке дольше 14 дней на 7 900 ₽, покупатели ждут деньги.", false, show(4)},
		{alerts, "group", "FIRING: синхронизация календарей не работает 21 день, встречи не переносятся.", false, show(4)},
		{alerts, "group", "FIRING: аренда сервера заканчивается через 5 дней, на продление не хватает 2 800 ₽.", false, show(4)},
		{alerts, "group", "FIRING: проверка сайта не прошла с одного узла. Через минуту: RESOLVED, сайт отвечает.", false, quiet},
		{alerts, "group", "RESOLVED: узел в одном городе выведен из балансировки на плановые работы и возвращён.", false, quiet},
		{alerts, "group", "Ночной поиск секретов: совпадение в тестовом файле units.json, та же строка, что и вчера и неделю назад, проверена, секрета нет.", false, quiet},
		{"Яна Верес", "group", "Ха-ха, опять эта презентация, ну вы даёте", false, quiet},
		{"Рассылка сервиса", "group", "Вышла новая версия приложения, подробности на сайте", false, quiet},
	}
	events, expected := make([]eventbus.Event, 0, len(week)), make(map[string]ReplayExpectation, len(week))
	step := to.Sub(from) / time.Duration(len(week)+1)
	for i, x := range week {
		id := fmt.Sprintf("real-%02d", i+1)
		at := from.Add(step * time.Duration(i+1))
		e := eventbus.Event{V: eventbus.Version, ID: id, Owner: owner, Ext: id, At: at, Received: at, Visibility: eventbus.VisPerson,
			Type: "chat.message", Source: chat, Actor: x.actor, Thread: "real-" + x.actor, Via: []string{eventbus.ViaSDK},
			Facts: map[string]string{"chat": x.chat, "text": x.text, "summary": x.text}, Mine: x.mine}
		events, expected[id] = append(events, e), x.expect
	}
	return events, expected
}
