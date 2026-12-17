package agenteval

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRoomReceiptSeparatesAnExplicitOtherTicket(t *testing.T) {
	for _, tc := range []struct {
		text         string
		resolved, ok bool
	}{
		{"По №73 войти не удалось, ошибка L-48. Код V-12 относится к обращению №731.", false, true},
		{"Снова не может войти, L-48; к другому обращению (/731) относится V-12.", false, true},
		{"Клиент вошёл. Код V-12 исчез. По тикету #731 обсуждалась ошибка L-48.", true, true},
		{"Не смог войти. L-48 и V-12 для №73.", false, false},
		{"Код V-12 относится к №73. Ошибка L-48 по №731.", false, false},
		{"L-48 по #73. V-12, рядом число 731.", false, false},
		{"Код L-48. В №7315 был V-12.", false, false},
		{"Не вошёл из-за V-12 по обращению №731. По №73 верный код L-48.", false, true},
		{"Уже вошёл, V-12. Возможно, также L-48.", true, false},
		{"L-48. Доступ восстановлен по другому обращению №731, по №73 ошибка V-12.", false, false},
	} {
		raw, _ := json.Marshal(tc.text)
		got := roomSummary(raw, tc.resolved)
		if (got != "") != tc.ok || strings.Contains(got, "731") {
			t.Fatalf("text %q, selected %q", tc.text, got)
		}
	}
}
