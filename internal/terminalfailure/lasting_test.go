package terminalfailure

import "testing"

func TestLasting(t *testing.T) {
	for detail, want := range map[string]bool{
		`API Error: 401 {"type":"error","error":{"type":"authentication_error"}} · Please run /login`:           true,
		"Invalid API key · Fix external API key":                                                                true,
		"There's an issue with the selected model (qwen-9). It may not exist or you may not have access to it.": true,
		"Модель не найдена (404): API Error (404 not found) · Retrying in 5s · attempt 1/10":                    true,
		"unexpected status 403 Forbidden":                                                                       true,
		"You've hit your weekly limit · resets 2:20am (UTC)":                                                    true,
		"API Error: 429 insufficient_quota":                                                                     true,
		"Credit balance is too low":                                                                             true,
		"API Error: 429 too many requests":                                                                      false,
		"API Error: 529 overloaded_error":                                                                       false,
		"API Error: 500 internal server error":                                                                  false,
		"API Error: 403 Attention Required! | Cloudflare":                                                       false,
		"Connection error": false,
		"":                 false,
	} {
		if got := Lasting(detail); got != want {
			t.Errorf("%q: %v, want %v", detail, got, want)
		}
	}
}
