package eventbus

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/store"
)

// Own triggers by API (docs/hub/event-bus.md, «Свой триггер по API»): a person's own system sends events
// with POST /events (emit.go). A kind of them — its source "api:<name>" and its type — becomes a trigger of the catalog
// with its first event, like every other kind. The person may declare the kind ahead with a JSON schema of its facts:
// then every event of it is checked against the schema and refused with the list of what is wrong.
//
// The schema is the part of JSON Schema that fits facts, which are a flat object of short strings: an object with
// properties, required and additionalProperties; each property a string, number, integer or boolean (written as a
// string) with enum, pattern, minLength, maxLength and format (date-time, date, uri, email). Any other keyword is
// refused when the schema is saved, so a schema never promises a check the hub does not make.

// APISourcePrefix starts the source of every event sent by API: such an event never passes for a connector's, a
// webhook's or the hub's own.
const APISourcePrefix = "api:"

// EventType is a kind of event a person's own system sends, declared ahead.
type EventType struct {
	Source  string          `json:"source"`
	Type    string          `json:"type"`
	Schema  json.RawMessage `json:"schema,omitempty"` // nil: the facts are taken as they come
	Created time.Time       `json:"created"`
	Updated time.Time       `json:"updated"`
}

// FactSchema is the schema of an event's facts.
type FactSchema struct {
	Meta                 string              `json:"$schema,omitempty"`
	ID                   string              `json:"$id,omitempty"`
	Title                string              `json:"title,omitempty"`
	Description          string              `json:"description,omitempty"`
	Type                 string              `json:"type,omitempty"` // "object" or empty
	Properties           map[string]FactProp `json:"properties,omitempty"`
	Required             []string            `json:"required,omitempty"`
	AdditionalProperties *bool               `json:"additionalProperties,omitempty"`

	patterns map[string]*regexp.Regexp
}

// FactProp is the schema of one fact.
type FactProp struct {
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Type        string   `json:"type,omitempty"` // string (the default), number, integer, boolean
	Enum        []string `json:"enum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	MinLength   *int     `json:"minLength,omitempty"`
	MaxLength   *int     `json:"maxLength,omitempty"`
	Format      string   `json:"format,omitempty"` // date-time, date, uri, email
	Examples    []string `json:"examples,omitempty"`
}

// FieldError is one thing wrong with a sent event or a schema.
type FieldError struct {
	Field   string `json:"field"`
	Problem string `json:"problem"`
}

const schemaMax = 16 << 10

var (
	propTypes = []string{"", "string", "number", "integer", "boolean"}
	formats   = []string{"", "date-time", "date", "uri", "email"}
	emailRe   = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
)

// ParseFactSchema reads a schema, refusing what the hub would not check. An empty or null schema is nil.
func ParseFactSchema(raw json.RawMessage) (*FactSchema, []FieldError) {
	if t := bytes.TrimSpace(raw); len(t) == 0 || string(t) == "null" {
		return nil, nil
	}
	if len(raw) > schemaMax {
		return nil, []FieldError{{"schema", fmt.Sprintf("длиннее %d байт", schemaMax)}}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s FactSchema
	if err := dec.Decode(&s); err != nil {
		return nil, []FieldError{{"schema", "не JSON Schema фактов: " + jsonProblem(err)}}
	}
	var errs []FieldError
	if s.Type != "" && s.Type != "object" {
		errs = append(errs, FieldError{"schema.type", `факты — объект: "object"`})
	}
	if len(s.Properties) > factsMax {
		errs = append(errs, FieldError{"schema.properties", fmt.Sprintf("фактов не больше %d", factsMax)})
	}
	s.patterns = map[string]*regexp.Regexp{}
	for _, k := range sortedKeys(s.Properties) {
		p, f := s.Properties[k], "schema.properties."+k
		if len(k) > factKey || !factRe.MatchString(k) {
			errs = append(errs, FieldError{f, "имя факта: латиница, цифры и _, с буквы, до 40 символов"})
		}
		if !slices.Contains(propTypes, p.Type) {
			errs = append(errs, FieldError{f + ".type", "string, number, integer или boolean: факты — строки"})
		}
		if !slices.Contains(formats, p.Format) {
			errs = append(errs, FieldError{f + ".format", "date-time, date, uri или email"})
		}
		if p.Pattern != "" {
			re, err := regexp.Compile(p.Pattern)
			if err != nil || len(p.Pattern) > 500 {
				errs = append(errs, FieldError{f + ".pattern", "не регулярное выражение (RE2) или длиннее 500"})
			} else {
				s.patterns[k] = re
			}
		}
		if (p.MinLength != nil && *p.MinLength < 0) || (p.MaxLength != nil && *p.MaxLength < 0) {
			errs = append(errs, FieldError{f, "minLength и maxLength не меньше 0"})
		}
	}
	for _, k := range s.Required {
		if _, ok := s.Properties[k]; !ok && !factRe.MatchString(k) {
			errs = append(errs, FieldError{"schema.required", fmt.Sprintf("%q — не имя факта", k)})
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	return &s, nil
}

// Check gives what is wrong with the facts of an event under the schema, in a stable order.
func (s *FactSchema) Check(facts map[string]string) []FieldError {
	if s == nil {
		return nil
	}
	var errs []FieldError
	for _, k := range s.Required {
		if _, ok := facts[k]; !ok {
			errs = append(errs, FieldError{"facts." + k, "обязательный факт не передан"})
		}
	}
	for _, k := range sortedKeys(facts) {
		v, f := facts[k], "facts."+k
		p, ok := s.Properties[k]
		if !ok {
			if s.AdditionalProperties != nil && !*s.AdditionalProperties {
				errs = append(errs, FieldError{f, "такого факта нет в схеме"})
			}
			continue
		}
		if problem := p.check(v, s.patterns[k]); problem != "" {
			errs = append(errs, FieldError{f, problem})
		}
	}
	return errs
}

func (p FactProp) check(v string, re *regexp.Regexp) string {
	switch p.Type {
	case "number":
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return "ждём число"
		}
	case "integer":
		if _, err := strconv.ParseInt(v, 10, 64); err != nil {
			return "ждём целое число"
		}
	case "boolean":
		if v != "true" && v != "false" {
			return `ждём "true" или "false"`
		}
	}
	if len(p.Enum) > 0 && !slices.Contains(p.Enum, v) {
		return "одно из: " + strings.Join(p.Enum, ", ")
	}
	n := utf8.RuneCountInString(v)
	if p.MinLength != nil && n < *p.MinLength {
		return fmt.Sprintf("короче %d символов", *p.MinLength)
	}
	if p.MaxLength != nil && n > *p.MaxLength {
		return fmt.Sprintf("длиннее %d символов", *p.MaxLength)
	}
	if re != nil && !re.MatchString(v) {
		return "не подходит под pattern " + p.Pattern
	}
	switch p.Format {
	case "date-time":
		if _, err := time.Parse(time.RFC3339, v); err != nil {
			return "ждём время RFC 3339"
		}
	case "date":
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return "ждём дату ГГГГ-ММ-ДД"
		}
	case "uri":
		if u, err := url.Parse(v); err != nil || u.Scheme == "" {
			return "ждём адрес со схемой"
		}
	case "email":
		if !emailRe.MatchString(v) {
			return "ждём адрес почты"
		}
	}
	return ""
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validAPIKind checks the source and type of a kind sent by API.
func validAPIKind(source, typ string) []FieldError {
	var errs []FieldError
	name, ok := strings.CutPrefix(source, APISourcePrefix)
	if !ok || name == "" || len(source) > sourceMax || !sourceRe.MatchString(source) {
		errs = append(errs, FieldError{"source", `"api:<имя>": латиница в нижнем регистре, цифры, ".", "_" и "-"`})
	}
	if len(typ) > typeMax || !typeRe.MatchString(typ) {
		errs = append(errs, FieldError{"type", `"<домен>.<что>" в нижнем регистре, например deploy.finished`})
	}
	return errs
}

// DeclareType saves a kind of the owner's own events with its schema (nil: none).
func (b *Bus) DeclareType(ctx context.Context, owner, by string, source, typ string, schema json.RawMessage) error {
	if errs := validAPIKind(source, typ); len(errs) > 0 {
		return invalid("%s: %s", errs[0].Field, errs[0].Problem)
	}
	text := ""
	if s, errs := ParseFactSchema(schema); len(errs) > 0 {
		return invalid("%s: %s", errs[0].Field, errs[0].Problem)
	} else if s != nil {
		var buf bytes.Buffer
		if err := json.Compact(&buf, schema); err != nil {
			return invalid("schema: %v", err)
		}
		text = buf.String()
	}
	ms := store.Ms(b.now())
	_, err := b.db.Exec(ctx, `INSERT INTO bus_event_types (owner_id, source, type, schema, created_by, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (owner_id, source, type) DO UPDATE SET schema = excluded.schema, updated_at = excluded.updated_at`,
		owner, source, typ, text, by, ms, ms)
	return err
}

// EventTypes lists the owner's declared kinds.
func (b *Bus) EventTypes(ctx context.Context, owner string) ([]EventType, error) {
	rows, err := b.db.Query(ctx, `SELECT source, type, schema, created_at, updated_at FROM bus_event_types WHERE owner_id = ? ORDER BY source, type`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventType{}
	for rows.Next() {
		var t EventType
		var schema string
		var created, updated int64
		if err := rows.Scan(&t.Source, &t.Type, &schema, &created, &updated); err != nil {
			return nil, err
		}
		if schema != "" {
			t.Schema = json.RawMessage(schema)
		}
		t.Created, t.Updated = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		out = append(out, t)
	}
	return out, rows.Err()
}

// DropType forgets a declared kind; its trigger and its events stay.
func (b *Bus) DropType(ctx context.Context, owner, source, typ string) (bool, error) {
	res, err := b.db.Exec(ctx, `DELETE FROM bus_event_types WHERE owner_id = ? AND source = ? AND type = ?`, owner, source, typ)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// schemaOf is the schema of a declared kind; nil when the kind is not declared or has none.
func (b *Bus) schemaOf(ctx context.Context, owner, source, typ string) (*FactSchema, error) {
	var text string
	err := b.db.QueryRow(ctx, `SELECT schema FROM bus_event_types WHERE owner_id = ? AND source = ? AND type = ?`, owner, source, typ).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && text == "") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s, errs := ParseFactSchema(json.RawMessage(text))
	if len(errs) > 0 {
		return nil, fmt.Errorf("eventbus: the saved schema of %s/%s: %s", source, typ, errs[0].Problem)
	}
	return s, nil
}

func invalidFields(code, message string, errs []FieldError) error {
	return httpx.New(http.StatusBadRequest, code, message).With("fields", errs)
}

func (b *Bus) listTypes(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	ts, err := b.EventTypes(r.Context(), pr.User.ID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"types": ts})
	return nil
}

// putType is PUT /events/types {source, type, schema}: the person declares a kind of their own events, with or
// without a schema. A token may not: what a system may send is the person's decision.
func (b *Bus) putType(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	if pr.Token != nil {
		return errScope
	}
	var in struct {
		Source string          `json:"source"`
		Type   string          `json:"type"`
		Schema json.RawMessage `json:"schema"`
	}
	if err := httpx.Decode(r, &in); err != nil {
		return err
	}
	in.Source, in.Type = strings.TrimSpace(in.Source), strings.TrimSpace(in.Type)
	errs := validAPIKind(in.Source, in.Type)
	if _, serrs := ParseFactSchema(in.Schema); len(serrs) > 0 {
		errs = append(errs, serrs...)
	}
	if len(errs) > 0 {
		return invalidFields("invalid_request", "Тип события не сохранён", errs)
	}
	if err := b.DeclareType(r.Context(), pr.User.ID, pr.User.ID, in.Source, in.Type, in.Schema); err != nil {
		if errors.Is(err, ErrInvalid) {
			return httpx.New(http.StatusBadRequest, "invalid_request", err.Error())
		}
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// dropType is DELETE /events/types?source=&type=.
func (b *Bus) dropType(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	if pr.Token != nil {
		return errScope
	}
	ok, err := b.DropType(r.Context(), pr.User.ID, r.URL.Query().Get("source"), r.URL.Query().Get("type"))
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
