// Package widgetcatalog is the registry of the widget catalog v1: one JSON file per block type in
// registry/ holds the props schema with limits and tones, the fixtures of its states and the hint for the model.
// The Go and TypeScript types are generated from it (go run ./tools/widgetgen), the hub and the CLI validate a
// block {type, version, props} against it and refuse the wrong one with a W1xx code and the path of the field.
package widgetcatalog

import (
	"embed"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

//go:embed registry/*.json
var registryFS embed.FS

// Codes of the W1xx check: what is wrong with a block of the catalog.
const (
	CodeEnvelope    = "W100" // not {type, version, props}, or too big
	CodeUnknownType = "W101" // type is not in the catalog
	CodeVersion     = "W102" // the version of the type is not served
	CodeUnknownProp = "W103" // a field the schema does not have (was silently dropped before)
	CodeRequired    = "W104" // a required field is missing or empty
	CodeType        = "W105" // a field of the wrong JSON type
	CodeLimit       = "W106" // longer, bigger or shorter than the limit
	CodeEnum        = "W107" // a value outside the list (tone, ...)
	CodeURL         = "W108" // not an HTTPS address without credentials
)

// MaxBlockBytes bounds one block as the CLI sends it.
const MaxBlockBytes = 16 << 10

// Schema is the subset of JSON Schema the registry uses.
type Schema struct {
	Type                 string             `json:"type"`
	Properties           map[string]*Schema `json:"properties,omitempty"`
	Required             []string           `json:"required,omitempty"`
	AdditionalProperties *bool              `json:"additionalProperties,omitempty"`
	Items                *Schema            `json:"items,omitempty"`
	MaxLength            *int               `json:"maxLength,omitempty"`
	MinItems             *int               `json:"minItems,omitempty"`
	MaxItems             *int               `json:"maxItems,omitempty"`
	Minimum              *float64           `json:"minimum,omitempty"`
	Maximum              *float64           `json:"maximum,omitempty"`
	Enum                 []string           `json:"enum,omitempty"`
	Format               string             `json:"format,omitempty"`
	Pattern              string             `json:"pattern,omitempty"`
	pattern              *regexp.Regexp
}

// Fixture is one state of a block for the gallery and the tests.
type Fixture struct {
	Name  string         `json:"name"`
	State string         `json:"state"`
	Props map[string]any `json:"props"`
}

// Block is one type of the catalog.
type Block struct {
	Type       string    `json:"type"`
	Version    int       `json:"version"`
	LegacyKind string    `json:"legacyKind"`
	Title      string    `json:"title"`
	Hint       string    `json:"hint"`
	Props      *Schema   `json:"props"`
	Fixtures   []Fixture `json:"fixtures"`
}

// Error is one finding of the check: the code, the path of the field and what is wrong.
type Error struct {
	Code string
	Path string
	Msg  string
}

func (e Error) Error() string { return e.Code + " " + e.Path + ": " + e.Msg }

var (
	loadOnce sync.Once
	blocks   []*Block
	byType   map[string]*Block
	loadErr  error
)

func load() {
	entries, err := registryFS.ReadDir("registry")
	if err != nil {
		loadErr = err
		return
	}
	byType = map[string]*Block{}
	for _, e := range entries {
		raw, err := registryFS.ReadFile("registry/" + e.Name())
		if err != nil {
			loadErr = err
			return
		}
		var b Block
		if err := json.Unmarshal(raw, &b); err != nil {
			loadErr = fmt.Errorf("%s: %w", e.Name(), err)
			return
		}
		if b.Type == "" || b.Props == nil || b.Version < 1 || b.LegacyKind == "" {
			loadErr = fmt.Errorf("%s: type, version, legacyKind and props are required", e.Name())
			return
		}
		if err := b.Props.compile(); err != nil {
			loadErr = fmt.Errorf("%s: %w", e.Name(), err)
			return
		}
		blocks = append(blocks, &b)
		byType[b.Type] = &b
	}
	sort.Slice(blocks, func(i, j int) bool { return blocks[i].Type < blocks[j].Type })
}

func (s *Schema) compile() error {
	if s.Pattern != "" {
		re, err := regexp.Compile(s.Pattern)
		if err != nil {
			return err
		}
		s.pattern = re
	}
	for _, p := range s.Properties {
		if err := p.compile(); err != nil {
			return err
		}
	}
	if s.Items != nil {
		return s.Items.compile()
	}
	return nil
}

// Blocks lists the catalog by type.
func Blocks() []*Block {
	loadOnce.Do(load)
	if loadErr != nil {
		panic("widgetcatalog: " + loadErr.Error())
	}
	return blocks
}

// Lookup is the block of a type.
func Lookup(t string) (*Block, bool) {
	Blocks()
	b, ok := byType[t]
	return b, ok
}

// Envelope reports whether a decoded JSON object is a catalog block (has type and props, no legacy kind).
func Envelope(obj map[string]any) bool {
	_, hasKind := obj["kind"]
	_, hasType := obj["type"]
	_, hasProps := obj["props"]
	return !hasKind && hasType && hasProps
}

// Check validates a decoded block {type, version, props}; it returns every finding, none when the block is right.
func Check(obj map[string]any) []Error {
	var errs []Error
	t, _ := obj["type"].(string)
	if t == "" {
		return []Error{{CodeEnvelope, "type", "block needs a type string: {type, version, props}"}}
	}
	b, ok := Lookup(t)
	if !ok {
		return []Error{{CodeUnknownType, "type", fmt.Sprintf("%q is not in the catalog; types: %s", t, strings.Join(Types(), ", "))}}
	}
	for k := range obj {
		if k != "type" && k != "version" && k != "props" {
			errs = append(errs, Error{CodeUnknownProp, k, "the block has only type, version and props"})
		}
	}
	if v, ok := obj["version"].(float64); !ok || v != float64(b.Version) {
		errs = append(errs, Error{CodeVersion, "version", fmt.Sprintf("%s is served at version %d", t, b.Version)})
	}
	props, ok := obj["props"].(map[string]any)
	if !ok {
		return append(errs, Error{CodeEnvelope, "props", "props must be an object"})
	}
	return append(errs, b.Props.check("props", props)...)
}

// CheckRaw validates a block given as JSON text.
func CheckRaw(raw []byte) (map[string]any, []Error) {
	if len(raw) > MaxBlockBytes {
		return nil, []Error{{CodeEnvelope, "", fmt.Sprintf("block is longer than %d KiB", MaxBlockBytes>>10)}}
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, []Error{{CodeEnvelope, "", "block is not a JSON object"}}
	}
	return obj, Check(obj)
}

// Types lists the type names of the catalog.
func Types() []string {
	out := make([]string, 0, len(Blocks()))
	for _, b := range Blocks() {
		out = append(out, b.Type)
	}
	return out
}

func (s *Schema) check(path string, v any) []Error {
	switch s.Type {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return []Error{{CodeType, path, "must be an object"}}
		}
		var errs []Error
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			p, known := s.Properties[k]
			if !known {
				if s.AdditionalProperties != nil && !*s.AdditionalProperties {
					errs = append(errs, Error{CodeUnknownProp, path + "." + k, "field is not in the schema"})
				}
				continue
			}
			errs = append(errs, p.check(path+"."+k, m[k])...)
		}
		for _, k := range s.Required {
			if val, ok := m[k]; !ok || val == nil || val == "" {
				errs = append(errs, Error{CodeRequired, path + "." + k, "required field is missing"})
			}
		}
		return errs
	case "array":
		a, ok := v.([]any)
		if !ok {
			return []Error{{CodeType, path, "must be an array"}}
		}
		var errs []Error
		if s.MaxItems != nil && len(a) > *s.MaxItems {
			errs = append(errs, Error{CodeLimit, path, fmt.Sprintf("at most %d items, got %d", *s.MaxItems, len(a))})
		}
		if s.MinItems != nil && len(a) < *s.MinItems {
			errs = append(errs, Error{CodeLimit, path, fmt.Sprintf("at least %d items, got %d", *s.MinItems, len(a))})
		}
		if s.Items != nil {
			for i, it := range a {
				errs = append(errs, s.Items.check(fmt.Sprintf("%s[%d]", path, i), it)...)
			}
		}
		return errs
	case "string":
		str, ok := v.(string)
		if !ok {
			return []Error{{CodeType, path, "must be a string"}}
		}
		var errs []Error
		if n := utf8.RuneCountInString(str); s.MaxLength != nil && n > *s.MaxLength {
			errs = append(errs, Error{CodeLimit, path, fmt.Sprintf("at most %d characters, got %d", *s.MaxLength, n)})
		}
		if len(s.Enum) > 0 && !contains(s.Enum, str) {
			errs = append(errs, Error{CodeEnum, path, fmt.Sprintf("%q is not one of: %s", str, strings.Join(s.Enum, ", "))})
		}
		if s.pattern != nil && !s.pattern.MatchString(str) {
			errs = append(errs, Error{CodeLimit, path, "does not match " + s.Pattern})
		}
		if s.Format == "icon" && str != "" && !KnownIcon(str) {
			errs = append(errs, Error{CodeEnum, path, fmt.Sprintf("%q is not an icon of the design; widget_catalog lists the icons", str)})
		}
		if s.Format == "date-time" && str != "" {
			if _, err := time.Parse(time.RFC3339, str); err != nil {
				errs = append(errs, Error{CodeType, path, "must be an ISO 8601 time with a zone, like 2026-12-04T10:00:00Z"})
			}
		}
		if s.Format == "https-url" && str != "" {
			if u, err := url.Parse(str); err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
				errs = append(errs, Error{CodeURL, path, "must be an https address without credentials"})
			}
		}
		return errs
	case "boolean":
		if _, ok := v.(bool); !ok {
			return []Error{{CodeType, path, "must be true or false"}}
		}
		return nil
	case "integer", "number":
		n, ok := v.(float64)
		if !ok {
			return []Error{{CodeType, path, "must be a number"}}
		}
		if s.Type == "integer" && n != float64(int64(n)) {
			return []Error{{CodeType, path, "must be an integer"}}
		}
		var errs []Error
		if s.Minimum != nil && n < *s.Minimum {
			errs = append(errs, Error{CodeLimit, path, fmt.Sprintf("at least %v, got %v", *s.Minimum, n)})
		}
		if s.Maximum != nil && n > *s.Maximum {
			errs = append(errs, Error{CodeLimit, path, fmt.Sprintf("at most %v, got %v", *s.Maximum, n)})
		}
		return errs
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Format is the text of the findings for the agent: one line per finding.
func Format(errs []Error) string {
	lines := make([]string, len(errs))
	for i, e := range errs {
		lines[i] = e.Error()
	}
	return strings.Join(lines, "\n")
}

// Prompt is the catalog for the model: what to send and which types there are.
func Prompt() string {
	var sb strings.Builder
	sb.WriteString("Результат-объект передавай блоком каталога --result '{\"type\":T,\"version\":1,\"props\":{...}}'. Лишние поля, длиннее лимита и не HTTPS-ссылки отклоняются с кодом W1xx и путём поля: исправь и отправь снова, ничего не обрезается молча. tone — neutral, ok, warn, danger или info. Типы:\n")
	for _, b := range Blocks() {
		fmt.Fprintf(&sb, "- %s: %s Поля: %s.\n", b.Type, b.Hint, b.Props.fieldList())
	}
	return sb.String()
}

func (s *Schema) fieldList() string {
	names := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		n := k
		if contains(s.Required, k) {
			n += "*"
		}
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
