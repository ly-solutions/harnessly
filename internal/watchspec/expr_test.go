package watchspec

import (
	"errors"
	"strings"
	"testing"
)

func testEnv() map[string]any {
	return map[string]any{
		"event": map[string]any{
			"type": "chat.poll", "source": "telegram-account", "thread": "tg:-100", "actor": "Рома", "mine": false,
			"facts": map[string]any{"poll_votes": "3,1,0", "poll_total": "4", "reactions": "👍2,❤1", "msg": "77"},
		},
		"facts":   map[string]any{"poll_votes": "3,1,0", "poll_total": "4", "reactions": "👍2,❤1", "msg": "77"},
		"content": "Переносим встречу на 15:30, ок?",
		"state":   map[string]any{"count": 2.0, "name": "зал", "list": []any{"a", "b"}},
		"vars":    map[string]any{"n": 7.0},
		"steps":   map[string]any{"read": map[string]any{"options": []any{map[string]any{"votes": 4.0}}, "closed": false}},
		"now":     1_700_000_000_000.0,
		"poll":    false,
	}
}

func TestExprEvaluates(t *testing.T) {
	cases := []struct {
		src  string
		want any
	}{
		{`1 + 2 * 3`, 7.0},
		{`(1 + 2) * 3`, 9.0},
		{`10 / 4`, 2.5},
		{`10 % 4`, 2.0},
		{`-3 + 1`, -2.0},
		{`1 / 0`, nil},
		{`"a" + "b"`, "ab"},
		{`"n=" + 3`, "n=3"},
		{`facts.poll_total`, "4"},
		{`facts.poll_total >= 4`, true},
		{`facts.poll_total == 4`, true},
		{`facts.poll_total > "10"`, false}, // numeric strings compare as numbers
		{`sum(facts.poll_votes)`, 4.0},
		{`num(first(facts.poll_votes))`, 3.0},
		{`num(last(facts.poll_votes))`, 0.0},
		{`sum(facts.reactions)`, 3.0},
		{`num("👍12")`, 12.0},
		{`num("нет")`, nil},
		{`max(facts.poll_votes)`, 3.0},
		{`min(facts.poll_votes)`, 0.0},
		{`count(facts.poll_votes)`, 3.0},
		{`count(facts.poll_votes, "0")`, 1.0},
		{`len(content)`, 31.0},
		{`len(state.list)`, 2.0},
		{`len(null)`, 0.0},
		{`type`, "chat.poll"},
		{`actor`, "Рома"},
		{`mine`, false},
		{`!mine`, true},
		{`not mine`, true},
		{`type == "chat.poll" && !mine`, true},
		{`type == "chat.message" || actor == "рома"`, true}, // == folds case
		{`content contains "перенос"`, true},
		{`content not contains "отмена"`, true},
		{`content matches "(?i)\\d{1,2}:\\d{2}"`, true},
		{`content not matches "^Нет"`, true},
		{`content startswith "переНОС"`, true},
		{`content endswith "ок?"`, true},
		{`actor in ["Тимофей", "Рома"]`, true},
		{`actor not in ["Тимофей"]`, true},
		{`state.list contains "b"`, true},
		{`state contains "name"`, true},
		{`state.count + 1`, 3.0},
		{`state.missing`, nil},
		{`state.missing.deeper`, nil},
		{`state.missing >= 1`, false}, // a missing field never compares
		{`state.missing == null`, true},
		{`state.missing == ""`, true},
		{`has(state.missing)`, false},
		{`has(state.name)`, true},
		{`default(state.missing, 5)`, 5.0},
		{`default(state.name, 5)`, "зал"},
		{`steps.read.options[0].votes`, 4.0},
		{`steps.read.options[-1].votes`, 4.0},
		{`steps.read.options[5]`, nil},
		{`steps.read["closed"]`, false},
		{`vars.n > 5 ? "много" : "мало"`, "много"},
		{`vars.n > 50 ? "много" : vars.n > 5 ? "средне" : "мало"`, "средне"},
		{`lower("АБВ")`, "абв"},
		{`upper("abc")`, "ABC"},
		{`trim("  x ")`, "x"},
		{`split("a; b", ";")`, []any{"a", "b"}},
		{`join(["a", "b"], "-")`, "a-b"},
		{`keys(state)`, []any{"count", "list", "name"}},
		{`hours(2)`, 7_200_000.0},
		{`minutes(1) + days(1)`, 86_460_000.0},
		{`now() - hours(1) < now()`, true},
		{`int(7.9)`, 7.0},
		{`round(7.5)`, 8.0},
		{`abs(-2)`, 2.0},
		{`any(facts.poll_votes, "0")`, true},
		{`all(facts.poll_votes, "0")`, false},
		{`any([false, 0, ""])`, false},
		{`true and false or true`, true},
		{`'одинарные'`, "одинарные"},
		{`"кавычка \" внутри"`, `кавычка " внутри`},
		{`poll`, false},
	}
	env := testEnv()
	for _, c := range cases {
		e, err := Parse(c.src)
		if err != nil {
			t.Errorf("%s: parse: %v", c.src, err)
			continue
		}
		got, err := e.Eval(env)
		if err != nil {
			t.Errorf("%s: eval: %v", c.src, err)
			continue
		}
		if !sameValue(got, c.want) {
			t.Errorf("%s = %#v, want %#v", c.src, got, c.want)
		}
	}
}

func sameValue(a, b any) bool {
	if la, ok := a.([]any); ok {
		lb, ok := b.([]any)
		if !ok || len(la) != len(lb) {
			return false
		}
		for i := range la {
			if !sameValue(la[i], lb[i]) {
				return false
			}
		}
		return true
	}
	return a == b
}

func TestExprRefusesWhatItCannotRead(t *testing.T) {
	for _, src := range []string{
		``, `   `, `1 +`, `(1`, `[1, 2`, `foo(`, `unknown_fn(1)`, `"unclosed`, `a.`, `1 ? 2`, `@`, `a == == b`,
		`content matches "("`, strings.Repeat("a", MaxExprLen+1),
	} {
		if _, err := Parse(src); err == nil || !errors.Is(err, ErrExpr) {
			t.Errorf("%q: parsed, err %v", src, err)
		}
	}
}

func TestExprRuntimeErrors(t *testing.T) {
	env := testEnv()
	for _, src := range []string{`"a" - 1`, `-"abc"`, `content matches state.name + "("`} {
		e := MustParse(src)
		if _, err := e.Eval(env); err == nil || !errors.Is(err, ErrExpr) {
			t.Errorf("%s: no error (%v)", src, err)
		}
	}
	// A missing operand of arithmetic is null, not an error: a field that did not come yet.
	if v, err := MustParse(`state.none - 1`).Eval(env); err != nil || v != nil {
		t.Fatalf("missing operand: %v %v", v, err)
	}
}

func TestExprIsDeterministicAndBounded(t *testing.T) {
	e := MustParse(`sum(facts.poll_votes) >= 4 && content matches "(?i)перенос"`)
	env := testEnv()
	first, _ := e.Eval(env)
	for range 100 {
		if v, _ := e.Eval(env); v != first {
			t.Fatal("the same environment gave another value")
		}
	}
	// A long list is evaluated within the step budget or refused, never hangs.
	big := make([]any, 100000)
	for i := range big {
		big[i] = 1.0
	}
	env["state"] = map[string]any{"big": big}
	if _, err := MustParse(`sum(state.big)`).Eval(env); err != nil {
		t.Fatalf("sum of a big list: %v", err)
	}
	var b strings.Builder
	for range 400 {
		b.WriteString("1 + ")
	}
	b.WriteString("1")
	if v, err := MustParse(b.String()).Eval(env); err != nil || v != 401.0 {
		t.Fatalf("long sum: %v %v", v, err)
	}
}

func TestTruthy(t *testing.T) {
	for v, want := range map[any]bool{nil: false, false: false, true: true, 0.0: false, 1.0: true, "": false, "0": false,
		"false": false, "FALSE": false, "x": true, " ": false} {
		if Truthy(v) != want {
			t.Errorf("Truthy(%#v) != %v", v, want)
		}
	}
	if Truthy([]any{}) || !Truthy([]any{1}) || Truthy(map[string]any{}) {
		t.Error("lists and maps")
	}
}

func TestExprPaths(t *testing.T) {
	got := MustParse(`facts.a > state.b && content contains vars.c ? steps.x[state.i] : now()`).Paths()
	want := []string{"facts", "state", "content", "vars", "steps"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("paths %v", got)
	}
}
