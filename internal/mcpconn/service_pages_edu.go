package mcpconn

// guidesEdu are the pages of the universities' services.
var guidesEdu = map[string]guide{
	"cu-lms": {
		About:   "The LMS of the Central University (my.centraluniversity.ru): your courses, their weeks, the materials, homework and tests with their deadlines and scores. The agent reads it with the session cookie of your browser and changes nothing: late days and submissions stay yours to do in the LMS.",
		AboutRu: "LMS Центрального университета (my.centraluniversity.ru): ваши курсы, недели, материалы, домашние задания и тесты с дедлайнами и баллами. Агент читает её с cookie сессии вашего браузера и ничего не меняет: лейт-дни и сдачу вы делаете в самой LMS.",
		Can: []string{
			"List your courses and the weeks of a course",
			"Show the homework and tests of a week with their deadlines",
			"Tell the state and score of a task and the late days spent on it",
			"Show your balance of late days",
			"Give a download link of a course file",
		},
		CanRu: []string{
			"Покажет ваши курсы и недели курса",
			"Покажет домашние задания и тесты недели с дедлайнами",
			"Расскажет статус и балл задания и сколько на него ушло лейт-дней",
			"Покажет остаток лейт-дней",
			"Даст ссылку на скачивание файла курса",
		},
		Steps: []string{
			"Sign in to my.centraluniversity.ru in your browser as usual.",
			"Open DevTools (F12) → Application (Storage in Firefox) → Cookies → https://my.centraluniversity.ru and copy the value of bff.cookie.",
			"Paste it in the field below and press Connect: the connection is checked by reading your student profile.",
			"The cookie lives as long as your session in the browser. When the LMS signs you out, the connection asks to sign in again: repeat the steps with a new cookie.",
		},
		StepsRu: []string{
			"Войдите на my.centraluniversity.ru в браузере как обычно.",
			"Откройте DevTools (F12) → Application (в Firefox — «Хранилище») → Cookies → https://my.centraluniversity.ru и скопируйте значение bff.cookie.",
			"Вставьте его в поле ниже и нажмите «Подключить»: соединение проверяется чтением вашего профиля студента.",
			"Cookie живёт, пока жива сессия в браузере. Когда LMS вас разлогинит, подключение попросит войти заново: повторите шаги с новым cookie.",
		},
		Links: []Link{
			link(LinkHome, "https://my.centraluniversity.ru/"),
			link(LinkDocs, "https://github.com/Andrew-the-Programmer/CU_LMS_MCP"),
		},
	},
	"hse": {
		About:   "The student services of HSE University: SmartLMS (edu.hse.ru), the personal account lk.hse.ru with its schedule, and a feed of what changed in them. The open source server hse-mcp signs in with your HSE account in a headless browser on this machine and keeps the session there. Writes to the university (submissions, certificate requests) are off: the catalog never switches them on.",
		AboutRu: "Студенческие сервисы ВШЭ: SmartLMS (edu.hse.ru), личный кабинет lk.hse.ru с расписанием и лента того, что в них изменилось. Открытый сервер hse-mcp входит под вашей учёткой ВШЭ в браузере без окна на этой машине и хранит сессию там же. Запись в университет (сдача работ, заказ справок) выключена: каталог её не включает.",
		Can: []string{
			"List your SmartLMS courses",
			"Show your schedule from the personal account",
			"Tell what changed: new grades, assignments and schedule changes",
			"Wake an agent or a digest on each change, without repeats",
		},
		CanRu: []string{
			"Покажет ваши курсы в SmartLMS",
			"Покажет расписание из личного кабинета",
			"Расскажет, что изменилось: новые оценки, задания и изменения расписания",
			"Разбудит агента или дайджест на каждое изменение, без повторов",
		},
		Steps: []string{
			"Type your HSE e-mail (login@edu.hse.ru) and password below. They stay in the safe of this machine and reach only the hse-mcp process.",
			"Press Connect. The first start downloads the server and a headless Chromium (a few minutes) and signs in once; the session is kept on this machine.",
			"When HSE asks for a second factor or the password changes, the connection asks to sign in again: type the new password and press Check.",
		},
		StepsRu: []string{
			"Введите почту ВШЭ (login@edu.hse.ru) и пароль ниже. Они хранятся в сейфе этой машины и попадают только в процесс hse-mcp.",
			"Нажмите «Подключить». Первый запуск скачивает сервер и Chromium без окна (несколько минут) и один раз входит; сессия хранится на этой машине.",
			"Если ВШЭ попросит второй фактор или пароль сменится, подключение попросит войти заново: введите новый пароль и нажмите «Проверить».",
		},
		Links: []Link{
			link(LinkDocs, "https://github.com/ihavealotofguap/hse-mcp"),
			link(LinkHome, "https://edu.hse.ru/"),
			link(LinkHome, "https://lk.hse.ru/"),
		},
	},
}
