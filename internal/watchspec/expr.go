// Package watchspec is the deterministic part of a watcher on the hub's event bus: what it listens to (a
// selector of composite keys), the condition over the event's fields (a small expression language), the script of
// steps that fetches more or polls when no event comes, its lifetime and the actions it renders. It knows nothing of
// the database, the models or the connections: the hub gives it a Caller and a Checker, a test gives it fakes, and
// the CLI checks a spec with it before the hub sees it.
package watchspec

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The expression language. An expression reads the environment of a watcher (event, content, facts, state, steps,
// vars, now) and gives a value: a number, a string, a bool, null, a list or a map.
//
//	facts.poll_votes                 a path; a missing part is null
//	num(facts.total) >= 4            comparisons; a numeric string compares as a number
//	type == "chat.message" && !mine  logic: && || !
//	content contains "перенос"       case-insensitive substring; also: list contains item
//	content matches "(?i)перен(ос|если)"  regular expression
//	actor in ["Рома", "Тимофей"]     membership
//	sum(facts.poll_votes) >= 4       functions: num len lower upper trim sum max min split has first last
//	                                 now hours minutes days int round abs join keys
//	state.count + 1                  arithmetic: + - * / %; + joins strings
//
// The language has no loops and no assignment: an expression always ends, and the same environment gives the same value.

// Expr is a parsed expression.
type Expr struct {
	src  string
	root node
}

// String is the source of the expression.
func (e *Expr) String() string { return e.src }

// ErrExpr is wrapped by every error of parsing or evaluating an expression.
var ErrExpr = errors.New("watchspec: expression")

func exprErr(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrExpr, fmt.Sprintf(format, a...))
}

// MaxExprLen bounds an expression.
const MaxExprLen = 2000

// Parse parses an expression.
func Parse(src string) (*Expr, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, exprErr("empty")
	}
	if len(src) > MaxExprLen {
		return nil, exprErr("longer than %d bytes", MaxExprLen)
	}
	toks, err := lex(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	n, err := p.ternary()
	if err != nil {
		return nil, err
	}
	if p.peek().kind != tEOF {
		return nil, exprErr("unexpected %q at %d", p.peek().text, p.peek().pos)
	}
	if err := checkRegexps(n); err != nil {
		return nil, err
	}
	return &Expr{src: src, root: n}, nil
}

// MustParse is Parse for literals of tests and built-ins.
func MustParse(src string) *Expr {
	e, err := Parse(src)
	if err != nil {
		panic(err)
	}
	return e
}

// Eval evaluates the expression in env.
func (e *Expr) Eval(env map[string]any) (v any, err error) {
	ev := &evaluator{env: env}
	defer func() {
		if r := recover(); r != nil {
			if re, ok := r.(exprPanic); ok {
				v, err = nil, re.err
				return
			}
			panic(r)
		}
	}()
	return ev.eval(e.root), nil
}

// Bool evaluates the expression as a condition: its truth.
func (e *Expr) Bool(env map[string]any) (bool, error) {
	v, err := e.Eval(env)
	if err != nil {
		return false, err
	}
	return Truthy(v), nil
}

// Truthy is the truth of a value: null, false, 0, "", "0", "false" and an empty list or map are false.
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0 && !math.IsNaN(x)
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s != "" && s != "0" && s != "false"
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// ---- lexer

type tokKind int

const (
	tEOF tokKind = iota
	tNum
	tStr
	tIdent
	tOp
)

type token struct {
	kind tokKind
	text string
	num  float64
	pos  int
}

var ops = []string{"&&", "||", "==", "!=", "<=", ">=", "(", ")", "[", "]", ",", ".", "!", "<", ">", "+", "-", "*", "/", "%", "?", ":"}

func lex(src string) ([]token, error) {
	var out []token
	i := 0
	for i < len(src) {
		r, size := utf8.DecodeRuneInString(src[i:])
		switch {
		case unicode.IsSpace(r):
			i += size
		case r >= '0' && r <= '9':
			j := i
			for j < len(src) && (src[j] >= '0' && src[j] <= '9' || src[j] == '.') {
				j++
			}
			n, err := strconv.ParseFloat(src[i:j], 64)
			if err != nil {
				return nil, exprErr("bad number %q at %d", src[i:j], i)
			}
			out = append(out, token{kind: tNum, text: src[i:j], num: n, pos: i})
			i = j
		case r == '"' || r == '\'':
			j := i + 1
			var b strings.Builder
			closed := false
			for j < len(src) {
				c := src[j]
				if c == '\\' && j+1 < len(src) {
					switch src[j+1] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					default:
						b.WriteByte(src[j+1])
					}
					j += 2
					continue
				}
				if rune(c) == r {
					closed = true
					j++
					break
				}
				b.WriteByte(c)
				j++
			}
			if !closed {
				return nil, exprErr("unclosed string at %d", i)
			}
			out = append(out, token{kind: tStr, text: b.String(), pos: i})
			i = j
		case r == '_' || unicode.IsLetter(r) || r == '$':
			j := i
			for j < len(src) {
				r2, s2 := utf8.DecodeRuneInString(src[j:])
				if r2 != '_' && r2 != '$' && !unicode.IsLetter(r2) && !unicode.IsDigit(r2) {
					break
				}
				j += s2
			}
			out = append(out, token{kind: tIdent, text: src[i:j], pos: i})
			i = j
		default:
			matched := false
			for _, op := range ops {
				if strings.HasPrefix(src[i:], op) {
					out = append(out, token{kind: tOp, text: op, pos: i})
					i += len(op)
					matched = true
					break
				}
			}
			if !matched {
				return nil, exprErr("unexpected %q at %d", string(r), i)
			}
		}
	}
	return append(out, token{kind: tEOF, pos: len(src)}), nil
}

// ---- parser

type node interface{}

type (
	litNode   struct{ v any }
	pathNode  struct{ parts []node } // first is a name (string litNode), the rest are keys (litNode or expressions)
	unaryNode struct {
		op string
		x  node
	}
	binNode struct {
		op   string
		l, r node
	}
	listNode struct{ items []node }
	callNode struct {
		fn   string
		args []node
	}
)

type parser struct {
	toks []token
	i    int
}

func (p *parser) peek() token { return p.toks[p.i] }
func (p *parser) next() token { t := p.toks[p.i]; p.i++; return t }

func (p *parser) isOp(op string) bool {
	t := p.peek()
	return t.kind == tOp && t.text == op
}

func (p *parser) isWord(w string) bool {
	t := p.peek()
	return t.kind == tIdent && strings.EqualFold(t.text, w)
}

func (p *parser) expect(op string) error {
	if !p.isOp(op) {
		return exprErr("expected %q at %d, got %q", op, p.peek().pos, p.peek().text)
	}
	p.i++
	return nil
}

type condNode struct{ c, a, b node }

// ternary is c ? a : b.
func (p *parser) ternary() (node, error) {
	c, err := p.or()
	if err != nil || !p.isOp("?") {
		return c, err
	}
	p.next()
	a, err := p.ternary()
	if err != nil {
		return nil, err
	}
	if err := p.expect(":"); err != nil {
		return nil, err
	}
	b, err := p.ternary()
	if err != nil {
		return nil, err
	}
	return condNode{c, a, b}, nil
}

func (p *parser) or() (node, error) {
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	for p.isOp("||") || p.isWord("or") {
		p.next()
		r, err := p.and()
		if err != nil {
			return nil, err
		}
		l = binNode{"||", l, r}
	}
	return l, nil
}

func (p *parser) and() (node, error) {
	l, err := p.not()
	if err != nil {
		return nil, err
	}
	for p.isOp("&&") || p.isWord("and") {
		p.next()
		r, err := p.not()
		if err != nil {
			return nil, err
		}
		l = binNode{"&&", l, r}
	}
	return l, nil
}

func (p *parser) not() (node, error) {
	if p.isOp("!") || p.isWord("not") {
		p.next()
		x, err := p.not()
		if err != nil {
			return nil, err
		}
		return unaryNode{"!", x}, nil
	}
	return p.cmp()
}

var cmpWords = []string{"contains", "matches", "in", "startswith", "endswith"}

func (p *parser) cmp() (node, error) {
	l, err := p.add()
	if err != nil {
		return nil, err
	}
	for {
		t := p.peek()
		op := ""
		switch {
		case t.kind == tOp && slices.Contains([]string{"==", "!=", "<", "<=", ">", ">="}, t.text):
			op = t.text
		case t.kind == tIdent && slices.Contains(cmpWords, strings.ToLower(t.text)):
			op = strings.ToLower(t.text)
		case t.kind == tIdent && strings.EqualFold(t.text, "not") && p.i+1 < len(p.toks) &&
			p.toks[p.i+1].kind == tIdent && slices.Contains(cmpWords, strings.ToLower(p.toks[p.i+1].text)):
			p.next()
			op = "not " + strings.ToLower(p.peek().text)
		}
		if op == "" {
			return l, nil
		}
		p.next()
		r, err := p.add()
		if err != nil {
			return nil, err
		}
		l = binNode{op, l, r}
	}
}

func (p *parser) add() (node, error) {
	l, err := p.mul()
	if err != nil {
		return nil, err
	}
	for p.isOp("+") || p.isOp("-") {
		op := p.next().text
		r, err := p.mul()
		if err != nil {
			return nil, err
		}
		l = binNode{op, l, r}
	}
	return l, nil
}

func (p *parser) mul() (node, error) {
	l, err := p.unary()
	if err != nil {
		return nil, err
	}
	for p.isOp("*") || p.isOp("/") || p.isOp("%") {
		op := p.next().text
		r, err := p.unary()
		if err != nil {
			return nil, err
		}
		l = binNode{op, l, r}
	}
	return l, nil
}

func (p *parser) unary() (node, error) {
	if p.isOp("-") {
		p.next()
		x, err := p.unary()
		if err != nil {
			return nil, err
		}
		return unaryNode{"-", x}, nil
	}
	return p.primary()
}

func (p *parser) primary() (node, error) {
	t := p.next()
	switch t.kind {
	case tNum:
		return litNode{t.num}, nil
	case tStr:
		return litNode{t.text}, nil
	case tOp:
		switch t.text {
		case "(":
			n, err := p.ternary()
			if err != nil {
				return nil, err
			}
			return n, p.expect(")")
		case "[":
			var items []node
			for !p.isOp("]") {
				n, err := p.ternary()
				if err != nil {
					return nil, err
				}
				items = append(items, n)
				if !p.isOp(",") {
					break
				}
				p.next()
			}
			return listNode{items}, p.expect("]")
		}
	case tIdent:
		switch strings.ToLower(t.text) {
		case "true":
			return litNode{true}, nil
		case "false":
			return litNode{false}, nil
		case "null", "nil":
			return litNode{nil}, nil
		}
		if p.isOp("(") {
			p.next()
			fn := strings.ToLower(t.text)
			if _, ok := funcs[fn]; !ok {
				return nil, exprErr("unknown function %s()", t.text)
			}
			var args []node
			for !p.isOp(")") {
				n, err := p.ternary()
				if err != nil {
					return nil, err
				}
				args = append(args, n)
				if !p.isOp(",") {
					break
				}
				p.next()
			}
			return callNode{fn, args}, p.expect(")")
		}
		parts := []node{litNode{t.text}}
		for p.isOp(".") || p.isOp("[") {
			if p.next().text == "." {
				k := p.next()
				if k.kind != tIdent && k.kind != tNum {
					return nil, exprErr("expected a name after . at %d", k.pos)
				}
				parts = append(parts, litNode{k.text})
				continue
			}
			k, err := p.ternary()
			if err != nil {
				return nil, err
			}
			parts = append(parts, k)
			if err := p.expect("]"); err != nil {
				return nil, err
			}
		}
		return pathNode{parts}, nil
	case tEOF:
		return nil, exprErr("unexpected end")
	}
	return nil, exprErr("unexpected %q at %d", t.text, t.pos)
}

// A regular expression given as a literal is checked when parsed, not at the first event.
func checkRegexps(n node) error {
	switch x := n.(type) {
	case binNode:
		if (x.op == "matches" || x.op == "not matches") && isLit(x.r) {
			if s, ok := x.r.(litNode).v.(string); ok {
				if _, err := regexp.Compile(s); err != nil {
					return exprErr("bad regular expression %q: %v", s, err)
				}
			}
		}
		if err := checkRegexps(x.l); err != nil {
			return err
		}
		return checkRegexps(x.r)
	case unaryNode:
		return checkRegexps(x.x)
	case condNode:
		for _, i := range []node{x.c, x.a, x.b} {
			if err := checkRegexps(i); err != nil {
				return err
			}
		}
	case listNode:
		for _, i := range x.items {
			if err := checkRegexps(i); err != nil {
				return err
			}
		}
	case callNode:
		for _, i := range x.args {
			if err := checkRegexps(i); err != nil {
				return err
			}
		}
	}
	return nil
}

func isLit(n node) bool { _, ok := n.(litNode); return ok }

// Paths lists the first names of the paths an expression reads (event, facts, state…), for validation.
func (e *Expr) Paths() []string {
	var out []string
	var walk func(n node)
	walk = func(n node) {
		switch x := n.(type) {
		case pathNode:
			name := x.parts[0].(litNode).v.(string)
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
			for _, p := range x.parts[1:] {
				walk(p)
			}
		case binNode:
			walk(x.l)
			walk(x.r)
		case unaryNode:
			walk(x.x)
		case condNode:
			walk(x.c)
			walk(x.a)
			walk(x.b)
		case listNode:
			for _, i := range x.items {
				walk(i)
			}
		case callNode:
			for _, i := range x.args {
				walk(i)
			}
		}
	}
	walk(e.root)
	return out
}

// ---- evaluator

type exprPanic struct{ err error }

type evaluator struct {
	env   map[string]any
	steps int
}

const maxEvalSteps = 20000

func fail(format string, a ...any) { panic(exprPanic{exprErr(format, a...)}) }

func (ev *evaluator) eval(n node) any {
	ev.steps++
	if ev.steps > maxEvalSteps {
		fail("too long to evaluate")
	}
	switch x := n.(type) {
	case litNode:
		return x.v
	case listNode:
		out := make([]any, 0, len(x.items))
		for _, i := range x.items {
			out = append(out, ev.eval(i))
		}
		return out
	case pathNode:
		name := x.parts[0].(litNode).v.(string)
		var cur any = ev.env[name]
		if _, ok := ev.env[name]; !ok {
			// A bare name of the event's envelope (type, source, facts…) reads the event.
			if evt, ok := ev.env["event"].(map[string]any); ok {
				cur = evt[name]
			}
		}
		for _, p := range x.parts[1:] {
			var key any
			if l, ok := p.(litNode); ok {
				key = l.v
			} else {
				key = ev.eval(p)
			}
			cur = index(cur, key)
		}
		return cur
	case unaryNode:
		v := ev.eval(x.x)
		if x.op == "!" {
			return !Truthy(v)
		}
		f, ok := toNum(v)
		if !ok {
			fail("-%s: not a number", show(v))
		}
		return -f
	case binNode:
		switch x.op {
		case "&&":
			l := ev.eval(x.l)
			if !Truthy(l) {
				return false
			}
			return Truthy(ev.eval(x.r))
		case "||":
			l := ev.eval(x.l)
			if Truthy(l) {
				return true
			}
			return Truthy(ev.eval(x.r))
		}
		return binary(x.op, ev.eval(x.l), ev.eval(x.r))
	case condNode:
		if Truthy(ev.eval(x.c)) {
			return ev.eval(x.a)
		}
		return ev.eval(x.b)
	case callNode:
		args := make([]any, len(x.args))
		for i, a := range x.args {
			args[i] = ev.eval(a)
		}
		return funcs[x.fn](ev, args)
	}
	fail("unknown node")
	return nil
}

func index(cur any, key any) any {
	switch c := cur.(type) {
	case map[string]any:
		return c[fmt.Sprint(keyString(key))]
	case map[string]string:
		v, ok := c[fmt.Sprint(keyString(key))]
		if !ok {
			return nil
		}
		return v
	case []any:
		f, ok := toNum(key)
		if !ok {
			return nil
		}
		f = math.Trunc(f)
		if math.IsNaN(f) || f < -float64(len(c)) || f >= float64(len(c)) {
			return nil
		}
		i := int(f)
		if i < 0 {
			i += len(c)
		}
		if i < 0 || i >= len(c) {
			return nil
		}
		return c[i]
	case string:
		if s, ok := key.(string); ok && s == "length" {
			return float64(utf8.RuneCountInString(c))
		}
	}
	return nil
}

func keyString(k any) any {
	if f, ok := k.(float64); ok && f == math.Trunc(f) {
		return strconv.FormatInt(int64(f), 10)
	}
	return k
}

func toNum(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	}
	return 0, false
}

func show(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(x)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}

// Str is how a value reads as text (templates, keys).
func Str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case []any:
		parts := make([]string, len(x))
		for i, p := range x {
			parts[i] = Str(p)
		}
		return strings.Join(parts, ", ")
	}
	return fmt.Sprint(v)
}

func equal(l, r any) bool {
	if l == nil || r == nil {
		return (l == nil || l == "") && (r == nil || r == "")
	}
	lf, lok := toNum(l)
	rf, rok := toNum(r)
	_, lb := l.(bool)
	_, rb := r.(bool)
	if lok && rok && !lb && !rb {
		return lf == rf
	}
	if lb || rb {
		return Truthy(l) == Truthy(r)
	}
	return strings.EqualFold(Str(l), Str(r))
}

func binary(op string, l, r any) any {
	switch op {
	case "==":
		return equal(l, r)
	case "!=":
		return !equal(l, r)
	case "<", "<=", ">", ">=":
		lf, lok := toNum(l)
		rf, rok := toNum(r)
		if !lok || !rok {
			if l == nil || r == nil {
				return false // a missing field never compares
			}
			c := strings.Compare(Str(l), Str(r))
			return map[string]bool{"<": c < 0, "<=": c <= 0, ">": c > 0, ">=": c >= 0}[op]
		}
		return map[string]bool{"<": lf < rf, "<=": lf <= rf, ">": lf > rf, ">=": lf >= rf}[op]
	case "contains", "not contains":
		in := contains(l, r)
		if op == "contains" {
			return in
		}
		return !in
	case "in", "not in":
		in := contains(r, l)
		if op == "in" {
			return in
		}
		return !in
	case "startswith":
		return strings.HasPrefix(strings.ToLower(Str(l)), strings.ToLower(Str(r)))
	case "endswith":
		return strings.HasSuffix(strings.ToLower(Str(l)), strings.ToLower(Str(r)))
	case "matches", "not matches":
		re, err := regexp.Compile(Str(r))
		if err != nil {
			fail("bad regular expression %q", Str(r))
		}
		m := re.MatchString(Str(l))
		if op == "matches" {
			return m
		}
		return !m
	case "+":
		lf, lok := toNum(l)
		rf, rok := toNum(r)
		_, ls := l.(string)
		_, rs := r.(string)
		if lok && rok && !(ls && rs) {
			return lf + rf
		}
		return Str(l) + Str(r)
	case "-", "*", "/", "%":
		lf, lok := toNum(l)
		rf, rok := toNum(r)
		if !lok || !rok {
			if l == nil || r == nil {
				return nil
			}
			fail("%s %s %s: not numbers", show(l), op, show(r))
		}
		switch op {
		case "-":
			return lf - rf
		case "*":
			return lf * rf
		case "/":
			if rf == 0 {
				return nil
			}
			return lf / rf
		default:
			if rf == 0 {
				return nil
			}
			return math.Mod(lf, rf)
		}
	}
	fail("unknown operator %s", op)
	return nil
}

func contains(hay, needle any) bool {
	switch h := hay.(type) {
	case []any:
		for _, x := range h {
			if equal(x, needle) {
				return true
			}
		}
		return false
	case map[string]any:
		_, ok := h[Str(needle)]
		return ok
	case nil:
		return false
	}
	n := strings.ToLower(Str(needle))
	return n != "" && strings.Contains(strings.ToLower(Str(hay)), n)
}

// list reads a value as a list: a list as it is, a string of comma-separated parts as its parts.
func list(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case nil:
		return nil
	case string:
		if strings.TrimSpace(x) == "" {
			return nil
		}
		parts := strings.Split(x, ",")
		out := make([]any, len(parts))
		for i, p := range parts {
			out[i] = strings.TrimSpace(p)
		}
		return out
	}
	return []any{v}
}

type fn func(ev *evaluator, args []any) any

var funcs map[string]fn

func arg(args []any, i int) any {
	if i < len(args) {
		return args[i]
	}
	return nil
}

func init() {
	funcs = map[string]fn{
		"num": func(_ *evaluator, a []any) any {
			f, ok := toNum(arg(a, 0))
			if !ok {
				// "👍2" or "votes: 3": the first number in the text
				m := numRe.FindString(Str(arg(a, 0)))
				if m == "" {
					return nil
				}
				f, _ = strconv.ParseFloat(m, 64)
			}
			return f
		},
		"int": func(_ *evaluator, a []any) any {
			f, ok := toNum(arg(a, 0))
			if !ok {
				return nil
			}
			return math.Trunc(f)
		},
		"round": func(_ *evaluator, a []any) any {
			f, ok := toNum(arg(a, 0))
			if !ok {
				return nil
			}
			return math.Round(f)
		},
		"abs": func(_ *evaluator, a []any) any {
			f, ok := toNum(arg(a, 0))
			if !ok {
				return nil
			}
			return math.Abs(f)
		},
		"len": func(_ *evaluator, a []any) any {
			switch x := arg(a, 0).(type) {
			case string:
				return float64(utf8.RuneCountInString(x))
			case []any:
				return float64(len(x))
			case map[string]any:
				return float64(len(x))
			case nil:
				return 0.0
			}
			return 1.0
		},
		"lower": func(_ *evaluator, a []any) any { return strings.ToLower(Str(arg(a, 0))) },
		"upper": func(_ *evaluator, a []any) any { return strings.ToUpper(Str(arg(a, 0))) },
		"trim":  func(_ *evaluator, a []any) any { return strings.TrimSpace(Str(arg(a, 0))) },
		"has":   func(_ *evaluator, a []any) any { return Truthy(arg(a, 0)) },
		"split": func(_ *evaluator, a []any) any {
			sep := Str(arg(a, 1))
			if sep == "" {
				sep = ","
			}
			s := Str(arg(a, 0))
			if s == "" {
				return []any{}
			}
			parts := strings.Split(s, sep)
			out := make([]any, len(parts))
			for i, p := range parts {
				out[i] = strings.TrimSpace(p)
			}
			return out
		},
		"join": func(_ *evaluator, a []any) any {
			sep := ", "
			if len(a) > 1 {
				sep = Str(a[1])
			}
			l := list(arg(a, 0))
			parts := make([]string, len(l))
			for i, p := range l {
				parts[i] = Str(p)
			}
			return strings.Join(parts, sep)
		},
		"sum": func(_ *evaluator, a []any) any {
			total := 0.0
			for _, x := range flatten(a) {
				if f, ok := numOf(x); ok {
					total += f
				}
			}
			return total
		},
		"max": func(_ *evaluator, a []any) any {
			var out any
			for _, x := range flatten(a) {
				if f, ok := numOf(x); ok {
					if out == nil || f > out.(float64) {
						out = f
					}
				}
			}
			return out
		},
		"min": func(_ *evaluator, a []any) any {
			var out any
			for _, x := range flatten(a) {
				if f, ok := numOf(x); ok {
					if out == nil || f < out.(float64) {
						out = f
					}
				}
			}
			return out
		},
		"first": func(_ *evaluator, a []any) any {
			l := list(arg(a, 0))
			if len(l) == 0 {
				return nil
			}
			return l[0]
		},
		"last": func(_ *evaluator, a []any) any {
			l := list(arg(a, 0))
			if len(l) == 0 {
				return nil
			}
			return l[len(l)-1]
		},
		"keys": func(_ *evaluator, a []any) any {
			m, ok := arg(a, 0).(map[string]any)
			if !ok {
				return []any{}
			}
			ks := make([]string, 0, len(m))
			for k := range m {
				ks = append(ks, k)
			}
			slices.Sort(ks)
			out := make([]any, len(ks))
			for i, k := range ks {
				out[i] = k
			}
			return out
		},
		// now() is the watcher's clock in Unix milliseconds; minutes/hours/days(n) are spans in milliseconds.
		"now":     func(ev *evaluator, _ []any) any { f, _ := toNum(ev.env["now"]); return f },
		"minutes": func(_ *evaluator, a []any) any { f, _ := toNum(arg(a, 0)); return f * 60e3 },
		"hours":   func(_ *evaluator, a []any) any { f, _ := toNum(arg(a, 0)); return f * 3600e3 },
		"days":    func(_ *evaluator, a []any) any { f, _ := toNum(arg(a, 0)); return f * 86400e3 },
		// count(list, value) is how many items equal value; count(list) is its length.
		"count": func(_ *evaluator, a []any) any {
			l := list(arg(a, 0))
			if len(a) < 2 {
				return float64(len(l))
			}
			n := 0
			for _, x := range l {
				if equal(x, a[1]) {
					n++
				}
			}
			return float64(n)
		},
		// any(list, value) and all(list, value): whether some or every item equals value (truthy when value is omitted).
		"any": func(_ *evaluator, a []any) any {
			for _, x := range list(arg(a, 0)) {
				if (len(a) < 2 && Truthy(x)) || (len(a) >= 2 && equal(x, a[1])) {
					return true
				}
			}
			return false
		},
		"all": func(_ *evaluator, a []any) any {
			l := list(arg(a, 0))
			if len(l) == 0 {
				return false
			}
			for _, x := range l {
				if (len(a) < 2 && !Truthy(x)) || (len(a) >= 2 && !equal(x, a[1])) {
					return false
				}
			}
			return true
		},
		// default(x, y) is x unless it is null or "".
		"default": func(_ *evaluator, a []any) any {
			if x := arg(a, 0); x != nil && x != "" {
				return x
			}
			return arg(a, 1)
		},
	}
}

var numRe = regexp.MustCompile(`-?[0-9]+(\.[0-9]+)?`)

// numOf reads a number from a value or from the first number of its text ("👍2" → 2).
func numOf(v any) (float64, bool) {
	if f, ok := toNum(v); ok {
		return f, true
	}
	m := numRe.FindString(Str(v))
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(m, 64)
	return f, err == nil
}

func flatten(a []any) []any {
	var out []any
	for _, x := range a {
		out = append(out, list(x)...)
	}
	return out
}
