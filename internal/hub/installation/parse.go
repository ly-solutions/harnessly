package installation

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/ly-solutions/harnessly/internal/keyshape"
)

type kind int

const (
	kindObject kind = iota
	kindMap         // any key that `key` allows, one kind of value
	kindOnOff       // on, off, true, false → bool
	kindEnum        // one of `values`; on and off among them are also written true and false
	kindInt
	kindNumber // a number from min to max, with a fraction or without
	kindString // one line of text that `check` takes
	kindText   // what a person reads: one string for both languages, or {en, ru}; one line each, at most max characters
	kindList   // values of one kind, at most max of them; `unique` names the key that tells them apart
	kindScript // the text of a shell script, at most max bytes
)

// field is one place of the document: what the parser takes there and what the JSON Schema says of it.
type field struct {
	kind kind
	doc  string
	// props, required and short are an object's: with short, a scalar in the object's place stands for {<short>: scalar}.
	props    map[string]*field
	required []string
	short    string
	// key checks a name of a map: "" is fine, else what is wrong. known are the names to suggest.
	key   func(name string) string
	known []string
	item  *field
	// values are an enum's; refuse says why a value that is known elsewhere cannot be used here.
	values []string
	refuse map[string]string
	min    int
	max    int
	// check says what is wrong with a string and what to write instead; "" is fine.
	check func(s string) (why, hint string)
	// pattern is the string's shape for the JSON Schema.
	pattern string
	// after checks what the table cannot say of one object: fields that have to fit each other. It is called with what
	// could be read, also when something else of the object is wrong, so that all of it is said at once.
	after  func(p *parser, path string, value map[string]any)
	unique string
	// def is the value of a key that is absent.
	def any
}

// maxNodes bounds the walk: an alias repeats what it points at, and a few lines of them can stand for millions.
const maxNodes = 50_000

type parser struct {
	source   string
	problems []Problem
	lines    map[string]int
	nodes    int
	// presets are the ids of the document's templates, uses the places that name one: compared once all of it is read.
	presets []string
	uses    []use
}

// use is a place of the document that names something declared in another.
type use struct{ path, name string }

// Parse reads the text of a document. The document is usable only when no problem is an error (Errors); all of them are
// found at once. source is the name the messages give the text.
func Parse(raw []byte, source string) (*Document, []Problem) {
	p := &parser{source: source, lines: map[string]int{}}
	if len(raw) > MaxBytes {
		p.bad(0, "", fmt.Sprintf("the document is larger than %d KiB", MaxBytes>>10), "")
		return nil, p.problems
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc, more yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			p.bad(0, "", "the document is empty", "write at least schemaVersion: 1, or unset HUB_INSTALLATION_FILE")
			return nil, p.problems
		}
		p.syntax(err)
		return nil, p.problems
	}
	if err := dec.Decode(&more); err == nil {
		p.bad(more.Line, "", "a second document in one file", "keep one document: remove the line --- and what follows it")
	} else if !errors.Is(err, io.EOF) {
		p.syntax(err)
	}
	if len(doc.Content) != 1 {
		p.bad(0, "", "the document is empty", "write at least schemaVersion: 1")
		return nil, p.problems
	}
	root := doc.Content[0]
	p.secrets(root, "", 0)
	d := &Document{Source: source, lines: p.lines}
	values, clean := p.top(root)
	p.presetNames()
	for _, s := range sections {
		if v, ok := values[s.name]; ok && clean[s.name] && s.load != nil {
			s.load(p, v, d)
		}
	}
	if len(Errors(p.problems)) > 0 {
		p.sort()
		return nil, p.problems
	}
	d.SchemaVersion = SchemaVersion
	p.sort()
	return d, p.problems
}

// top reads the document's own keys. clean says the table had nothing against a section.
func (p *parser) top(root *yaml.Node) (map[string]any, map[string]bool) {
	values, clean := map[string]any{}, map[string]bool{}
	root = p.deref(root, "")
	if root == nil {
		return values, clean
	}
	if root.Kind != yaml.MappingNode {
		p.bad(root.Line, "", "the document is not a mapping", "it starts with schemaVersion: 1")
		return values, clean
	}
	names := []string{"schemaVersion"}
	for _, s := range sections {
		names = append(names, s.name)
	}
	pairs := p.pairs(root, "")
	version := false
	for _, kv := range pairs {
		if kv.name == "schemaVersion" {
			version = true
			if v := p.deref(kv.value, kv.name); v != nil && (v.Kind != yaml.ScalarNode || v.Value != strconv.Itoa(SchemaVersion)) {
				p.bad(v.Line, kv.name, "this hub reads version 1 only", "write schemaVersion: 1")
			}
			continue
		}
		i := slices.IndexFunc(sections, func(s section) bool { return s.name == kv.name })
		if i < 0 {
			p.unknown(kv.line, kv.name, kv.name, names)
			continue
		}
		before := len(p.problems)
		values[kv.name] = p.walk(kv.value, sections[i].field, kv.name)
		// A value that looks like a key was refused before the walk, which leaves it out.
		clean[kv.name] = len(p.problems) == before && !slices.ContainsFunc(p.problems, func(b Problem) bool {
			return b.Code == CodeSecret && !b.Warning && strings.HasPrefix(b.Path, kv.name)
		})
	}
	if !version {
		p.bad(root.Line, "schemaVersion", "is required", "write schemaVersion: 1 as the first line")
	}
	return values, clean
}

// walk checks a node against its field and gives its normalized value: maps, bools, strings and ints, with the short
// forms written out and the defaults in place. The value of a node with a problem is not used.
func (p *parser) walk(n *yaml.Node, f *field, path string) any {
	if n = p.deref(n, path); n == nil {
		return nil
	}
	if _, seen := p.lines[path]; !seen {
		p.lines[path] = n.Line
	}
	switch f.kind {
	case kindObject:
		return p.object(n, f, path)
	case kindMap:
		return p.mapping(n, f, path)
	case kindOnOff:
		if s, ok := p.scalar(n, path, "on or off"); ok {
			switch onOff(s) {
			case "on":
				return true
			case "off":
				return false
			}
			p.bad(n.Line, path, show(s)+" is neither on nor off", "write on or off")
		}
	case kindEnum:
		s, ok := p.scalar(n, path, oneOf(f.values))
		if !ok {
			return nil
		}
		if v := onOff(s); slices.Contains(f.values, v) {
			s = v
		}
		if why := f.refuse[s]; why != "" {
			p.bad(n.Line, path, why, "")
			return nil
		}
		if !slices.Contains(f.values, s) {
			hint := "write " + oneOf(f.values)
			if near := closest(s, f.values); near != "" {
				hint = fmt.Sprintf("did you mean %q? The values are %s", near, oneOf(f.values))
			}
			p.bad(n.Line, path, show(s)+" is not a value of this field", hint)
			return nil
		}
		return s
	case kindInt:
		if s, ok := p.scalar(n, path, "a whole number"); ok {
			v, err := strconv.Atoi(s)
			if err != nil || v < f.min || v > f.max {
				p.bad(n.Line, path, fmt.Sprintf("%s is not a whole number from %d to %d", show(s), f.min, f.max), "")
				return nil
			}
			return v
		}
	case kindNumber:
		if s, ok := p.scalar(n, path, "a number"); ok {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil || !(v >= float64(f.min) && v <= float64(f.max)) {
				p.bad(n.Line, path, fmt.Sprintf("%s is not a number from %d to %d", show(s), f.min, f.max), "")
				return nil
			}
			return v
		}
	case kindString:
		if s, ok := p.scalar(n, path, "a text"); ok {
			if keyshape.InText(s) {
				p.pasted(n.Line, path)
				return nil
			}
			s = strings.TrimSpace(s)
			if f.check != nil {
				if why, hint := f.check(s); why != "" {
					p.bad(n.Line, path, why, hint)
					return nil
				}
			}
			return s
		}
	case kindText:
		return p.text(n, f, path)
	case kindScript:
		if s, ok := p.scalar(n, path, "a script"); ok {
			switch {
			case strings.TrimSpace(s) == "":
				p.bad(n.Line, path, "is empty", "write the script under a line that ends with |")
			case len(s) > f.max:
				p.bad(n.Line, path, fmt.Sprintf("is longer than %d KiB", f.max>>10), "put the long part into a program of yours and call it here")
			case strings.ContainsRune(s, 0):
				p.bad(n.Line, path, "holds a NUL character", "write plain text")
			default:
				return s
			}
		}
	case kindList:
		return p.list(n, f, path)
	}
	return nil
}

func (p *parser) text(n *yaml.Node, f *field, path string) any {
	langs := map[string]*yaml.Node{"en": n, "ru": n}
	if n.Kind == yaml.MappingNode {
		langs = map[string]*yaml.Node{}
		for _, kv := range p.pairs(n, path) {
			if kv.name != "en" && kv.name != "ru" {
				p.unknown(kv.line, join(path, kv.name), kv.name, []string{"en", "ru"})
				continue
			}
			langs[kv.name] = kv.value
		}
	} else if n.Kind != yaml.ScalarNode {
		p.bad(n.Line, path, "expected a text or {en: ..., ru: ...}, got "+kindName(n), "")
		return nil
	}
	out := map[string]any{}
	for _, lang := range []string{"en", "ru"} {
		v := p.deref(langs[lang], path)
		if v == nil {
			continue
		}
		at := path
		if n.Kind == yaml.MappingNode {
			at = join(path, lang)
		} else if lang == "ru" {
			out[lang] = out["en"] // one string is both, and what is wrong with it was said
			continue
		}
		s, ok := p.scalar(v, at, "a text")
		if !ok {
			return nil
		}
		if keyshape.InText(s) {
			p.pasted(v.Line, at)
			return nil
		}
		s = strings.TrimSpace(s)
		switch {
		case s == "":
			p.bad(v.Line, at, "is empty", "write a text or remove the line")
			return nil
		case !(Text{En: s}).Fits(len(s)):
			p.bad(v.Line, at, "is not one line of plain text", "remove the line breaks and the control characters")
			return nil
		case !(Text{En: s}).Fits(f.max):
			p.bad(v.Line, at, fmt.Sprintf("is longer than %d characters", f.max), "")
			return nil
		}
		out[lang] = s
	}
	if len(out) == 0 {
		p.bad(n.Line, path, "has no text", "write a string, or {en: ..., ru: ...} with at least one of them")
		return nil
	}
	return out
}

func (p *parser) list(n *yaml.Node, f *field, path string) any {
	if n.Kind != yaml.SequenceNode {
		p.bad(n.Line, path, "expected a list, got "+kindName(n), "")
		return nil
	}
	if len(n.Content) > f.max {
		p.bad(n.Line, path, fmt.Sprintf("has %d entries, %d at most", len(n.Content), f.max), "")
		return nil
	}
	out, first := []any{}, map[string]string{}
	for i, c := range n.Content {
		at := fmt.Sprintf("%s[%d]", path, i)
		v := p.walk(c, f.item, at)
		out = append(out, v)
		name, _ := v.(string)
		if f.unique != "" {
			entry, _ := v.(map[string]any)
			name, _ = entry[f.unique].(string)
		}
		if name == "" {
			continue
		}
		if was, dup := first[name]; dup {
			p.bad(p.lines[at], at, fmt.Sprintf("%s is there already: %s", show(name), was), "keep one of them")
			continue
		}
		first[name] = at
	}
	return out
}

func (p *parser) object(n *yaml.Node, f *field, path string) any {
	out := map[string]any{}
	switch {
	case n.Kind == yaml.ScalarNode && f.short != "":
		out[f.short] = p.walk(n, f.props[f.short], path)
	case n.Kind != yaml.MappingNode:
		what := "a mapping"
		if f.short != "" {
			what = "a value or a mapping"
		}
		p.bad(n.Line, path, "expected "+what+", got "+kindName(n), "")
		return nil
	default:
		names := make([]string, 0, len(f.props))
		for name := range f.props {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, kv := range p.pairs(n, path) {
			at := join(path, kv.name)
			prop := f.props[kv.name]
			if prop == nil {
				p.unknown(kv.line, at, kv.name, names)
				continue
			}
			out[kv.name] = p.walk(kv.value, prop, at)
		}
		for _, name := range f.required {
			if _, ok := out[name]; !ok {
				p.bad(n.Line, join(path, name), "is required", "")
			}
		}
	}
	for name, prop := range f.props {
		if _, ok := out[name]; !ok && prop.def != nil {
			out[name] = prop.def
		}
	}
	if f.after != nil {
		f.after(p, path, out)
	}
	return out
}

func (p *parser) mapping(n *yaml.Node, f *field, path string) any {
	if n.Kind != yaml.MappingNode {
		p.bad(n.Line, path, "expected a mapping, got "+kindName(n), "")
		return nil
	}
	out := map[string]any{}
	for _, kv := range p.pairs(n, path) {
		at := join(path, kv.name)
		if f.key != nil {
			if why := f.key(kv.name); why != "" {
				hint := ""
				if near := closest(kv.name, f.known); near != "" {
					hint = fmt.Sprintf("did you mean %q?", near)
				}
				p.bad(kv.line, at, why, hint)
				continue
			}
		}
		out[kv.name] = p.walk(kv.value, f.item, at)
	}
	return out
}

type pair struct {
	name  string
	line  int
	value *yaml.Node
}

// pairs are the keys of a mapping, each once: a key written twice is a problem, and one taken in by a merge (<<) gives
// way to the mapping's own.
func (p *parser) pairs(n *yaml.Node, path string) []pair {
	var own, merged []pair
	seen := map[string]int{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.Tag == "!!merge" {
			from := []*yaml.Node{v}
			if v.Kind == yaml.SequenceNode {
				from = v.Content
			}
			for _, m := range from {
				m = p.deref(m, path)
				if m == nil {
					continue
				}
				if m.Kind != yaml.MappingNode {
					p.bad(m.Line, path, "<< takes a mapping", "")
					continue
				}
				merged = append(merged, p.pairs(m, path)...)
			}
			continue
		}
		if k.Kind != yaml.ScalarNode {
			p.bad(k.Line, path, "a key is a plain word", "")
			continue
		}
		if first, dup := seen[k.Value]; dup {
			p.bad(k.Line, join(path, k.Value), fmt.Sprintf("written twice, the first time on line %d", first), "keep one of them")
			continue
		}
		seen[k.Value] = k.Line
		own = append(own, pair{name: k.Value, line: k.Line, value: v})
	}
	for _, kv := range merged {
		if _, ok := seen[kv.name]; !ok {
			seen[kv.name] = kv.line
			own = append(own, kv)
		}
	}
	return own
}

// deref follows an alias to what it stands for; nil once the document is too large to walk.
func (p *parser) deref(n *yaml.Node, path string) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	p.nodes++
	if p.nodes > maxNodes {
		if p.nodes == maxNodes+1 {
			p.bad(0, path, "the document is too large once its aliases are written out", "")
		}
		return nil
	}
	return n
}

func (p *parser) scalar(n *yaml.Node, path, want string) (string, bool) {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		p.bad(n.Line, path, "expected "+want+", got "+kindName(n), "")
		return "", false
	}
	return n.Value, true
}

// pasted says once that a line holds a key. The pass over the whole document said it already (secrets), unless the text is
// an alias of a script, where a long word alone is no reason to refuse.
func (p *parser) pasted(line int, path string) {
	if slices.ContainsFunc(p.problems, func(b Problem) bool { return b.Code == CodeSecret && !b.Warning && b.Line == line }) {
		return
	}
	p.problems = append(p.problems, Problem{Code: CodeSecret, Source: p.source, Line: line, Path: safePath(path),
		Message: "this looks like a key or a password, not the name of one (value not shown)", Hint: secretHint})
}

const scriptSecretHint = "put the key into the safe, name it in secrets and use its variable; if the file was committed, replace the key"

const secretHint = "put the key into the safe and write the secret's name or vault:<path>#<key>; if the file was committed, replace the key"

// scriptPath are the places of the document that hold a script.
var scriptPath = regexp.MustCompile(`^checks\[\d+\]\.(check|fix\.script)$`)

// secrets refuses every value and key of the document that looks like a key: only names of secrets belong in it.
func (p *parser) secrets(n *yaml.Node, path string, depth int) {
	if n == nil || depth > 100 {
		return
	}
	switch n.Kind { // an alias is looked at where its anchor is
	case yaml.ScalarNode:
		if scriptPath.MatchString(path) {
			sure, maybe := keyshape.InScript(n.Value)
			if sure || maybe {
				b := Problem{Code: CodeSecret, Source: p.source, Line: n.Line, Path: path, Warning: !sure,
					Message: "the script holds a key (value not shown)", Hint: scriptSecretHint}
				if !sure {
					b.Message = "a long word of the script looks like a key (not shown)"
					b.Hint = "leave it if it is a checksum; for a key: " + scriptSecretHint
				}
				p.problems = append(p.problems, b)
			}
		} else if keyshape.InText(n.Value) {
			p.problems = append(p.problems, Problem{Code: CodeSecret, Source: p.source, Line: n.Line, Path: safePath(path),
				Message: "this looks like a key or a password, not the name of one (value not shown)", Hint: secretHint})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			p.secrets(n.Content[i], path, depth+1)
			p.secrets(n.Content[i+1], join(path, n.Content[i].Value), depth+1)
		}
	case yaml.SequenceNode:
		for i, c := range n.Content {
			p.secrets(c, fmt.Sprintf("%s[%d]", path, i), depth+1)
		}
	}
}

func (p *parser) bad(line int, path, message, hint string) {
	p.problems = append(p.problems, Problem{Code: CodeField, Source: p.source, Line: line, Path: safePath(path), Message: message, Hint: hint})
}

// line is the line of a path, or of the nearest thing around it that has one.
func (p *parser) line(path string) int {
	for path != "" {
		if l := p.lines[path]; l > 0 {
			return l
		}
		path = path[:max(0, strings.LastIndexAny(path, ".["))]
	}
	return 0
}

func (p *parser) unknown(line int, path, name string, known []string) {
	hint := "the fields here are " + strings.Join(known, ", ")
	if near := closest(name, known); near != "" {
		hint = fmt.Sprintf("did you mean %q?", near)
	}
	p.bad(line, path, "unknown field", hint)
}

var yamlLine = regexp.MustCompile(`^(?:yaml: )?(?:line (\d+): )?(.*)$`)

func (p *parser) syntax(err error) {
	line, text := 0, "not readable"
	if m := yamlLine.FindStringSubmatch(strings.SplitN(err.Error(), "\n", 2)[0]); m != nil {
		line, _ = strconv.Atoi(m[1])
		if text = m[2]; keyshape.InText(text) {
			text = "not readable"
		}
	}
	p.bad(line, "", "not YAML: "+text, "check the indentation and the quotes of that line")
}

func (p *parser) sort() {
	slices.SortStableFunc(p.problems, func(a, b Problem) int { return a.Line - b.Line })
}

// onOff is "on" or "off" for the ways YAML has of saying it, "" for anything else.
func onOff(s string) string {
	switch strings.ToLower(s) {
	case "on", "true":
		return "on"
	case "off", "false":
		return "off"
	}
	return ""
}

// show quotes a value for a message: short, and never one that looks like a key.
func show(s string) string {
	if keyshape.InText(s) {
		return "the value (not shown)"
	}
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) + "..."
	}
	return strconv.Quote(s)
}

func safePath(path string) string {
	inPart := slices.ContainsFunc(strings.FieldsFunc(path, func(r rune) bool { return r == '.' || r == '[' || r == ']' }), keyshape.InText)
	if !inPart && keyshape.InText(path) {
		return "(key not shown)" // a dot stands inside the key: no part of the path can be told to be free of it
	}
	if !inPart && !strings.ContainsFunc(path, func(r rune) bool { return r < ' ' }) {
		return path
	}
	head, _, _ := strings.Cut(path, ".")
	if keyshape.InText(head) || head == path {
		return "(key not shown)"
	}
	return head + ".(key not shown)"
}

func join(path, name string) string {
	if path == "" {
		return name
	}
	return path + "." + name
}

func kindName(n *yaml.Node) string {
	switch {
	case n.Kind == yaml.MappingNode:
		return "a mapping"
	case n.Kind == yaml.SequenceNode:
		return "a list"
	case n.Tag == "!!null":
		return "nothing"
	}
	return "one value"
}

func oneOf(values []string) string {
	if len(values) == 1 {
		return values[0]
	}
	return strings.Join(values[:len(values)-1], ", ") + " or " + values[len(values)-1]
}

// closest is the known name a misspelt one most likely means, "" for none near enough.
func closest(name string, known []string) string {
	best, at := "", max(1, len(name)/3)+1
	for _, k := range known {
		if d := distance(strings.ToLower(name), strings.ToLower(k)); d < at {
			best, at = k, d
		}
	}
	return best
}

func distance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := prev
			if a[i-1] != b[j-1] {
				cost++
			}
			prev = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}
