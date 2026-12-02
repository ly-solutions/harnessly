package sources

import (
	"errors"
	"html"
	"net/http"
)

// CallbackPath is where OAuth providers send the person back after a sign-in into a managed connection.
const CallbackPath = "/oauth/callback"

// CallbackHandler is GET /oauth/callback: the code exchanged for the connection's tokens, by its route. The page only
// says how it went; the code and the tokens never reach the browser or the log.
func (s *Service) CallbackHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		_, err := s.Callback(r.Context(), q.Get("state"), q.Get("code"), q.Get("error"))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
		title, text, status := "Подключение выполнено", "Окно можно закрыть: агенты на всех ваших машинах уже видят подключение.", http.StatusOK
		if err != nil {
			title, status = "Вход не удался", http.StatusBadRequest
			text = "Не получилось завершить вход."
			var oe *OAuthError
			if errors.As(err, &oe) {
				text = oe.Message
			} else if errors.Is(err, ErrInvalid) {
				text = "Вход устарел или уже использован: начните его заново."
			}
			s.log.Info("oauth callback failed", "error", err)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>` + html.EscapeString(title) +
			`</title><body style="font:16px system-ui;margin:3em auto;max-width:32em;padding:0 1em"><h1 style="font-size:1.3em">` + html.EscapeString(title) +
			`</h1><p>` + html.EscapeString(text) + `</p></body>`))
	})
}
