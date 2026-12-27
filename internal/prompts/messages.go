package prompts

import "github.com/ly-solutions/harnessly/internal/locale"

// The texts the routes answer people with. Each is picked by RUNTIME_LOCALE when the answer is built; the Russian ones
// are the previous runtime's texts, byte for byte.
var (
	msgUnknownModel   = locale.T("Unknown model", "Неизвестная модель")
	msgMenuInTerminal = locale.T("The agent opened a menu; answer it in the terminal", "Агент показал меню — ответьте в терминале")
	msgBadSession     = locale.T("Invalid session", "Неверная сессия")
	msgNoSession      = locale.T("Session not found", "Сессия не найдена")
	msgNoMirror       = locale.T("Could not read the agent's screen", "Не получилось прочитать экран агента")

	msgConflict = locale.T("The terminal input box already has text; send or clear it", "В поле ввода терминала уже есть текст — отправьте или сотрите его")
	msgMenu     = locale.T("Claude opened a menu; answer it in the card below", "Claude открыл меню — ответьте на него в карточке ниже")

	msgQueueFull  = locale.T("The queue already has too many messages", "В очереди уже слишком много сообщений")
	msgQueueEmpty = locale.T("Empty message", "Пустое сообщение")
)
