package dot

import (
	"strings"
	"testing"
)

// The feed's own kinds come with a tree of primitives, so one renderer draws them.
func TestLegacyKindsBecomeTrees(t *testing.T) {
	cases := map[string]struct{ raw, want string }{
		"meeting": {`{"kind":"meeting","title":"Созвон","meeting":{"startsAt":1764835200000,"endsAt":1764837000000,"joinUrl":"https://meet.example.com/x","participants":[{"name":"Анна Орлова","confirmed":true}],"prep":["Кобальт"],"artifacts":[{"kind":"doc","title":"Повестка","url":"https://docs.example.com/x"}]}}`,
			`"type":"meeting"`},
		"process": {`{"kind":"process","title":"Выкат","process":{"etaAt":1764835200000,"now":"тесты","stages":[{"label":"Сборка","progress":100},{"label":"Тесты","progress":40}]}}`,
			`"eta":"2025-12-04T08:00:00Z"`},
		"agenda": {`{"kind":"agenda","agenda":[{"startsAt":1764835200000,"endsAt":1764837000000,"title":"Ревью","tone":"deadline"}]}`,
			`"type":"agenda"`},
		"files": {`{"kind":"files","files":[{"name":"plan.xlsx","url":"https://example.com/plan.xlsx"}]}`, `"kind":"xls"`},
		"media": {`{"kind":"media","media":[{"kind":"video","url":"https://example.com/clip.mp4"}]}`, `"video":true`},
	}
	for name, c := range cases {
		r := decodeResult(c.raw)
		if r == nil || len(r.Tree) == 0 {
			t.Errorf("%s: no tree", name)
			continue
		}
		if !strings.Contains(string(r.Tree), c.want) {
			t.Errorf("%s: tree %s misses %s", name, r.Tree, c.want)
		}
	}
	if r := decodeResult(`{"kind":"meeting","title":"x","meeting":{"startsAt":1764835200000,"joinUrl":"https://meet.example.com/x"}}`); !strings.Contains(string(r.Tree), `"until"`) {
		t.Errorf("the join key ends with the meeting: %s", r.Tree)
	}
}
