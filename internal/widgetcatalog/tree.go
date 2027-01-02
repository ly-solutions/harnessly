package widgetcatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
)

// A widget is a declarative tree: every node is {type, version?, props?, children?}. The type is a
// primitive of primitives.json (card, list, stages, chart, keys, ...) or a block of the catalog, which is a preset
// that expands into primitives. The agent arranges primitives, the renderer draws them on the --hx-* tokens: a
// tree carries no colour, font or size of its own, so it cannot leave the design system.

//go:embed primitives.json
var primitivesJSON []byte

//go:embed icons.gen.txt
var iconsTxt string

var iconSet = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range strings.Fields(iconsTxt) {
		m[n] = true
	}
	return m
}()

// KnownIcon reports whether name is a glyph of the design's icon set.
func KnownIcon(name string) bool { return iconSet[name] }

// Icons lists the icon names a widget may use.
func Icons() []string {
	out := strings.Fields(iconsTxt)
	sort.Strings(out)
	return out
}

// Codes of the tree check, after the W100–W108 of a block.
const (
	CodeChildren = "W109" // children where the primitive has none, or too many
	CodeTree     = "W110" // the tree is too deep, too big or its root is not a card
	CodeAction   = "W111" // a key without what its action needs, two primary keys, choose without its options
)

// Limits of one tree.
const (
	MaxTreeBytes = 32 << 10
	MaxDepth     = 6
	MaxNodes     = 150
)

// Primitive is one building block of a tree.
type Primitive struct {
	Type     string  `json:"type"`
	Version  int     `json:"version"`
	Title    string  `json:"title"`
	Hint     string  `json:"hint"`
	Props    *Schema `json:"props"`
	Children *struct {
		Max int `json:"max"`
	} `json:"children,omitempty"`
	Examples []Example `json:"examples"`
}

// Example is one state of a primitive for the gallery, the tests and the model.
type Example struct {
	Name  string         `json:"name"`
	State string         `json:"state"`
	Node  map[string]any `json:"node"`
}

var (
	primOnce   sync.Once
	prims      []*Primitive
	primByType map[string]*Primitive
	primErr    error
)

func loadPrimitives() {
	if primErr = json.Unmarshal(primitivesJSON, &prims); primErr != nil {
		return
	}
	primByType = map[string]*Primitive{}
	for _, p := range prims {
		if p.Type == "" || p.Props == nil || p.Version < 1 {
			primErr = fmt.Errorf("primitive %q: type, version and props are required", p.Type)
			return
		}
		if err := p.Props.compile(); err != nil {
			primErr = fmt.Errorf("primitive %s: %w", p.Type, err)
			return
		}
		primByType[p.Type] = p
	}
}

// Primitives lists the primitives in the order of primitives.json.
func Primitives() []*Primitive {
	primOnce.Do(loadPrimitives)
	if primErr != nil {
		panic("widgetcatalog: " + primErr.Error())
	}
	return prims
}

// LookupPrimitive is the primitive of a type.
func LookupPrimitive(t string) (*Primitive, bool) {
	Primitives()
	p, ok := primByType[t]
	return p, ok
}

// IsWidget reports whether a decoded --result is new-form: a catalog block or a tree of primitives.
func IsWidget(obj map[string]any) bool { return Envelope(obj) || IsTree(obj) }

// IsTree reports whether a decoded JSON object is a widget tree: its root is a primitive.
func IsTree(obj map[string]any) bool {
	t, _ := obj["type"].(string)
	_, isPrim := LookupPrimitive(t)
	_, hasKind := obj["kind"]
	return isPrim && !hasKind
}

type treeWalk struct {
	nodes   int
	choices map[string]bool
	chooses []struct{ path, id string }
	errs    []Error
}

// CheckTree validates a widget tree: every node, the limits, the root and the actions. A block of the catalog
// may stand anywhere a node can; it is checked against its own schema.
func CheckTree(obj map[string]any) []Error {
	w := &treeWalk{choices: map[string]bool{}}
	if t, _ := obj["type"].(string); t != "card" {
		if _, ok := Lookup(t); !ok {
			w.errs = append(w.errs, Error{CodeTree, "type", "the root of a widget is a card (or a block of the catalog)"})
		}
	}
	w.node("", obj, 1)
	if w.nodes > MaxNodes {
		w.errs = append(w.errs, Error{CodeTree, "", fmt.Sprintf("at most %d nodes, got %d", MaxNodes, w.nodes)})
	}
	for _, c := range w.chooses {
		if !w.choices[c.id] {
			w.errs = append(w.errs, Error{CodeAction, c.path, fmt.Sprintf("choose sends %q, but the widget has no options or form with that id", c.id)})
		}
	}
	return w.errs
}

// CheckTreeRaw validates a tree given as JSON text.
func CheckTreeRaw(raw []byte) (map[string]any, []Error) {
	if len(raw) > MaxTreeBytes {
		return nil, []Error{{CodeTree, "", fmt.Sprintf("widget is longer than %d KiB", MaxTreeBytes>>10)}}
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, []Error{{CodeEnvelope, "", "widget is not a JSON object"}}
	}
	return obj, CheckTree(obj)
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

func (w *treeWalk) node(path string, obj map[string]any, depth int) {
	w.nodes++
	if depth > MaxDepth {
		w.errs = append(w.errs, Error{CodeTree, path, fmt.Sprintf("deeper than %d levels", MaxDepth)})
		return
	}
	t, _ := obj["type"].(string)
	if _, ok := Lookup(t); ok {
		for _, e := range Check(obj) {
			e.Path = join(path, e.Path)
			w.errs = append(w.errs, e)
		}
		return
	}
	p, ok := LookupPrimitive(t)
	if !ok {
		w.errs = append(w.errs, Error{CodeUnknownType, join(path, "type"), fmt.Sprintf("%q is neither a primitive nor a block; primitives: %s; blocks: %s", t, strings.Join(PrimitiveTypes(), ", "), strings.Join(Types(), ", "))})
		return
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if k != "type" && k != "version" && k != "props" && k != "children" {
			w.errs = append(w.errs, Error{CodeUnknownProp, join(path, k), "a node has only type, version, props and children"})
		}
	}
	if v, has := obj["version"]; has {
		if f, ok := v.(float64); !ok || f != float64(p.Version) {
			w.errs = append(w.errs, Error{CodeVersion, join(path, "version"), fmt.Sprintf("%s is served at version %d", t, p.Version)})
		}
	}
	props := map[string]any{}
	if raw, has := obj["props"]; has {
		m, ok := raw.(map[string]any)
		if !ok {
			w.errs = append(w.errs, Error{CodeType, join(path, "props"), "props must be an object"})
		} else {
			props = m
		}
	}
	w.errs = append(w.errs, p.Props.check(join(path, "props"), props)...)
	w.semantics(join(path, "props"), t, props)
	raw, has := obj["children"]
	if !has {
		return
	}
	kids, ok := raw.([]any)
	if !ok {
		w.errs = append(w.errs, Error{CodeType, join(path, "children"), "children must be an array of nodes"})
		return
	}
	if p.Children == nil {
		w.errs = append(w.errs, Error{CodeChildren, join(path, "children"), t + " has no children; put the content in props"})
		return
	}
	if len(kids) > p.Children.Max {
		w.errs = append(w.errs, Error{CodeChildren, join(path, "children"), fmt.Sprintf("%s takes at most %d children, got %d", t, p.Children.Max, len(kids))})
	}
	for i, k := range kids {
		kp := fmt.Sprintf("%s[%d]", join(path, "children"), i)
		m, ok := k.(map[string]any)
		if !ok {
			w.errs = append(w.errs, Error{CodeType, kp, "a child must be a node object"})
			continue
		}
		w.node(kp, m, depth+1)
	}
}

// semantics are the rules a schema cannot say: what an action needs, one primary key, ranges that match.
func (w *treeWalk) semantics(path, t string, props map[string]any) {
	switch t {
	case "options":
		if id, _ := props["id"].(string); id != "" {
			w.choices[id] = true
		}
		if opts, ok := props["options"].([]any); ok {
			if sel, ok := props["selected"].([]any); ok {
				mode, _ := props["mode"].(string)
				if mode != "multi" && len(sel) > 1 {
					w.errs = append(w.errs, Error{CodeLimit, path + ".selected", "a single choice selects at most one option"})
				}
				for i, s := range sel {
					if f, ok := s.(float64); ok && int(f) >= len(opts) {
						w.errs = append(w.errs, Error{CodeLimit, fmt.Sprintf("%s.selected[%d]", path, i), "no option with that index"})
					}
				}
			}
		}
	case "keys":
		items, _ := props["items"].([]any)
		primary := 0
		for i, it := range items {
			m, _ := it.(map[string]any)
			ip := fmt.Sprintf("%s.items[%d]", path, i)
			if b, _ := m["primary"].(bool); b {
				primary++
			}
			switch m["action"] {
			case "open":
				if s, _ := m["url"].(string); s == "" {
					w.errs = append(w.errs, Error{CodeAction, ip + ".url", "open needs url"})
				}
			case "copy", "reply":
				if s, _ := m["text"].(string); s == "" {
					w.errs = append(w.errs, Error{CodeAction, ip + ".text", fmt.Sprintf("%s needs text", m["action"])})
				}
			case "choose":
				if s, _ := m["choice"].(string); s == "" {
					w.errs = append(w.errs, Error{CodeAction, ip + ".choice", "choose needs the id of an options or form node"})
				} else {
					w.chooses = append(w.chooses, struct{ path, id string }{ip + ".choice", s})
				}
			}
		}
		if primary > 1 {
			w.errs = append(w.errs, Error{CodeAction, path + ".items", "at most one primary key"})
		}
	case "chart":
		pts, _ := props["points"].([]any)
		for _, k := range []string{"labels", "times"} {
			if l, ok := props[k].([]any); ok && len(l) != len(pts) {
				w.errs = append(w.errs, Error{CodeLimit, path + "." + k, fmt.Sprintf("%s has %d entries for %d points", k, len(l), len(pts))})
			}
		}
		if m, ok := props["mark"].(map[string]any); ok {
			if f, _ := m["index"].(float64); int(f) >= len(pts) {
				w.errs = append(w.errs, Error{CodeLimit, path + ".mark.index", "mark is past the last point"})
			}
		}
	case "media":
		items, _ := props["items"].([]any)
		for i, it := range items {
			m, _ := it.(map[string]any)
			img, _ := m["image"].(string)
			u, _ := m["url"].(string)
			if img == "" && u == "" {
				w.errs = append(w.errs, Error{CodeRequired, fmt.Sprintf("%s.items[%d].image", path, i), "a media item needs image (a preview) or url"})
			}
		}
	case "form":
		if id, _ := props["id"].(string); id != "" {
			w.choices[id] = true
		}
		fields, _ := props["fields"].([]any)
		seen := map[string]bool{}
		for i, it := range fields {
			m, _ := it.(map[string]any)
			fp := fmt.Sprintf("%s.fields[%d]", path, i)
			if id, _ := m["id"].(string); seen[id] {
				w.errs = append(w.errs, Error{CodeLimit, fp + ".id", "two fields with one id"})
			} else {
				seen[id] = true
			}
			opts, _ := m["options"].([]any)
			if m["kind"] == "select" && len(opts) < 2 {
				w.errs = append(w.errs, Error{CodeRequired, fp + ".options", "a select needs at least two options"})
			}
		}
	case "table":
		cols, _ := props["columns"].([]any)
		rows, _ := props["rows"].([]any)
		for i, r := range rows {
			if cells, ok := r.([]any); ok && len(cells) != len(cols) {
				w.errs = append(w.errs, Error{CodeLimit, fmt.Sprintf("%s.rows[%d]", path, i), fmt.Sprintf("the row has %d cells for %d columns", len(cells), len(cols))})
			}
		}
		if h, ok := props["highlight"].(float64); ok && int(h) >= len(cols) {
			w.errs = append(w.errs, Error{CodeLimit, path + ".highlight", "no column with that index"})
		}
	case "calendar":
		month, _ := props["month"].(string)
		days, _ := props["days"].([]any)
		for i, it := range days {
			m, _ := it.(map[string]any)
			if d, _ := m["date"].(string); month != "" && !strings.HasPrefix(d, month+"-") {
				w.errs = append(w.errs, Error{CodeLimit, fmt.Sprintf("%s.days[%d].date", path, i), "the day is not in the month " + month})
			}
		}
	case "archive":
		items, _ := props["items"].([]any)
		seen := map[string]bool{}
		for i, it := range items {
			m, _ := it.(map[string]any)
			id, _ := m["chat"].(string)
			if id != "" && seen[id] {
				w.errs = append(w.errs, Error{CodeLimit, fmt.Sprintf("%s.items[%d].chat", path, i), "the chat is listed twice"})
			}
			seen[id] = true
		}
	case "meeting":
		s, _ := props["start"].(string)
		e, _ := props["end"].(string)
		if s != "" && e != "" && e <= s {
			w.errs = append(w.errs, Error{CodeLimit, path + ".end", "the meeting ends before it starts"})
		}
	}
}

// PrimitiveTypes lists the primitive type names.
func PrimitiveTypes() []string {
	out := make([]string, 0, len(Primitives()))
	for _, p := range Primitives() {
		out = append(out, p.Type)
	}
	return out
}

// TreePrompt is the primitives for the model: what a node is and what each primitive takes.
func TreePrompt() string {
	var sb strings.Builder
	sb.WriteString("Виджет — дерево узлов {\"type\":T,\"props\":{...},\"children\":[...]}; корень — card. Узел — примитив или блок каталога (он раскрывается в примитивы). Цветов, шрифтов и размеров в дереве нет: только tone и size из списков. Время — ISO 8601, оно живое. Примитивы:\n")
	for _, p := range Primitives() {
		kids := ""
		if p.Children != nil {
			kids = fmt.Sprintf(" Дети: до %d.", p.Children.Max)
		}
		fmt.Fprintf(&sb, "- %s: %s Поля: %s.%s\n", p.Type, p.Hint, p.Props.fieldList(), kids)
	}
	return sb.String()
}
