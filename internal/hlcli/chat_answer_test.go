package hlcli

import (
	"encoding/json"
	"testing"
)

func TestChatAnswerArguments(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"tab-1"}, `{"id":"tab-1"}`},
		{[]string{"tab-1", "p:1#a", "--allow"}, `{"decision":"allow","gate":"p:1#a","id":"tab-1"}`},
		{[]string{"tab-1", "p:1#a", "--deny", "not now"}, `{"decision":"deny","gate":"p:1#a","id":"tab-1","reason":"not now"}`},
		{[]string{"tab-1", "q:1#a", "--pick", "1", "--pick=2,3"}, `{"decision":"pick","gate":"q:1#a","id":"tab-1","pick":["1","2,3"]}`},
		{[]string{}, ""},
		{[]string{"tab-1", "p:1#a"}, ""},
		{[]string{"tab-1", "--allow"}, ""},
		{[]string{"tab-1", "p:1#a", "--allow", "--deny", "x"}, ""},
		{[]string{"tab-1", "p:1#a", "--always"}, ""},
		{[]string{"tab-1", "p:1#a", "--deny"}, ""},
	} {
		body, err := chatAnswerBody(c.args)
		if (err != nil) != (c.want == "") {
			t.Errorf("%v: %v", c.args, err)
			continue
		}
		if raw, _ := json.Marshal(body); err == nil && string(raw) != c.want {
			t.Errorf("%v: %s", c.args, raw)
		}
	}
}
