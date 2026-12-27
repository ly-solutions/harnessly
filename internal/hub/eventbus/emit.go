package eventbus

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/hub/auth"
	"github.com/ly-solutions/harnessly/internal/hub/httpx"
	"github.com/ly-solutions/harnessly/internal/hub/ratelimit"
)

// POST /events (docs/hub/event-bus.md, «Свой триггер по API»): a person's own system — their code, their
// queue, a bank's service inside its perimeter — writes an event to the journal by itself, with a personal token of
// the scope events:emit. The event is the token's person's, it came via sdk, its source is "api:<name>": it never
// passes for a connector's or a webhook's. Like every event of the journal it carries no text: a title is taken and
// dropped, the facts are short strings for the rules. The same id of the same source a second time is answered 200
// with the event already written. Everything here is the hub's own: no outside service is asked.

// Limits of POST /events.
var (
	// EmitBody bounds a whole request: one event or a batch.
	EmitBody int64 = 1 << 20
	// EmitEvent bounds one event of it.
	EmitEvent = 64 << 10
	// EmitBatch is how many events one request may carry.
	EmitBatch = 500
)

const emitIDMax = 200

var (
	errEmitAuth  = httpx.New(http.StatusUnauthorized, "unauthenticated", "Нужен токен")
	errEmitScope = httpx.New(http.StatusForbidden, "forbidden", "Нет доступа")
)

// emitBody is the envelope a system sends.
type emitBody struct {
	ID         string         `json:"id"`
	Type       string         `json:"type"`
	Source     string         `json:"source"`
	OccurredAt string         `json:"occurred_at"`
	Facts      map[string]any `json:"facts"`
	Title      string         `json:"title"` // taken and dropped: the journal keeps no text
	URL        string         `json:"url"`
	Actor      string         `json:"actor"`
	Thread     string         `json:"thread"`
}

// Emitted is told of each new event sent by API, after it is journaled: the hub's rules match it there
// (automations). It gives how many rules queued a run.
type Emitted func(ctx context.Context, e Event) int

// OnEmit sets who is told of events sent by API.
func (b *Bus) OnEmit(fn Emitted) {
	b.mu.Lock()
	b.emitted = fn
	b.mu.Unlock()
}

// emitter is the handler of POST /events: a personal token only, never a session, and only one that may emit.
func (b *Bus) emitter(a *auth.Service) http.Handler {
	return httpx.Handler(func(w http.ResponseWriter, r *http.Request) error {
		pr, err := a.TokenPrincipal(r)
		if err != nil {
			return err
		}
		if pr == nil || pr.Token == nil {
			// A wrong token costs a lookup: an address that keeps guessing is slowed down.
			if ok, wait := b.lim.Allow("emit-bad:"+ratelimit.IPKey(a.ClientIP(r)), 60, time.Minute); !ok {
				return httpx.RateLimited(ratelimit.RetrySeconds(wait))
			}
			return errEmitAuth
		}
		if !pr.Can(auth.ScopeEventsEmit) {
			return errEmitScope
		}
		return b.emit(w, r, pr)
	})
}

// emitResult is what became of one event of a batch, as the sender reads it.
type emitResult struct {
	State  string       `json:"state"` // ok | dup | off | invalid
	ID     string       `json:"id,omitempty"`
	Seq    int64        `json:"seq,omitempty"`
	Fields []FieldError `json:"fields,omitempty"`
}

func (b *Bus) emit(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	ctx := r.Context()
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, EmitBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return httpx.New(http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("Запрос больше %d КиБ", EmitBody>>10))
		}
		return httpx.New(http.StatusBadRequest, "invalid_request", "Не удалось прочитать запрос")
	}
	// One event is an object; a batch is an array of them.
	trimmed := bytes.TrimSpace(raw)
	batch := len(trimmed) > 0 && trimmed[0] == '['
	var items []json.RawMessage
	if batch {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return invalidFields("invalid_request", "Пачка не принята", []FieldError{{"body", "массив событий: " + jsonProblem(err)}})
		}
		if len(items) == 0 || len(items) > EmitBatch {
			return invalidFields("invalid_request", "Пачка не принята", []FieldError{{"body", fmt.Sprintf("от 1 до %d событий", EmitBatch)}})
		}
	} else {
		if len(trimmed) > EmitEvent {
			return httpx.New(http.StatusRequestEntityTooLarge, "too_large", fmt.Sprintf("Событие больше %d КиБ", EmitEvent>>10))
		}
		items = []json.RawMessage{trimmed}
	}
	ok, wait, lim, err := b.takeEmit(ctx, pr.Token.ID, pr.User.ID, len(items))
	if err != nil {
		return err
	}
	if !ok {
		if wait == 0 {
			return httpx.New(http.StatusBadRequest, "batch_too_big", fmt.Sprintf("Пачка больше всплеска токена: не больше %d событий за раз", lim.Burst))
		}
		return httpx.RateLimited(ratelimit.RetrySeconds(wait))
	}

	// Each event is checked by itself: one bad event never fails the batch.
	now := b.now()
	results := make([]emitResult, len(items))
	events := make([]Event, 0, len(items))
	at := make([]int, 0, len(items)) // the place in results of each of events
	schemas := map[[2]string]*FactSchema{}
	bySchema := make([]bool, len(items)) // refused by the schema of its type, not by the envelope
	for i, item := range items {
		if len(item) > EmitEvent {
			results[i] = emitResult{State: StateInvalid, Fields: []FieldError{{"body", fmt.Sprintf("событие больше %d КиБ", EmitEvent>>10)}}}
			continue
		}
		var in emitBody
		dec := json.NewDecoder(bytes.NewReader(item))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&in); err != nil {
			results[i] = emitResult{State: StateInvalid, Fields: []FieldError{{"body", jsonProblem(err)}}}
			continue
		}
		e, errs := in.event(pr.User.ID, now)
		if len(errs) == 0 {
			key := [2]string{e.Source, e.Type}
			schema, seen := schemas[key]
			if !seen {
				if schema, err = b.schemaOf(ctx, e.Owner, e.Source, e.Type); err != nil {
					return err
				}
				schemas[key] = schema
			}
			errs = schema.Check(e.Facts)
			bySchema[i] = len(errs) > 0
		}
		if len(errs) > 0 {
			results[i] = emitResult{State: StateInvalid, Fields: errs}
			continue
		}
		events = append(events, e)
		at = append(at, i)
	}
	outs, err := b.AppendBatch(ctx, events)
	if err != nil {
		return err
	}
	b.mu.RLock()
	fn := b.emitted
	b.mu.RUnlock()
	rules := 0
	for j, o := range outs {
		res := emitResult{State: o.State, ID: o.Event.ID, Seq: o.Event.Seq}
		switch o.State {
		case StateInvalid:
			res = emitResult{State: StateInvalid, Fields: []FieldError{{"body", o.Err.Error()}}}
		case StateOff:
			res = emitResult{State: StateOff}
		case StateOK:
			if fn != nil {
				rules += fn(ctx, o.Event)
			}
		}
		results[at[j]] = res
	}
	if batch {
		count := map[string]int{StateOK: 0, StateDup: 0, StateOff: 0, StateInvalid: 0}
		for _, x := range results {
			count[x.State]++
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": results, "ok": count[StateOK], "dup": count[StateDup],
			"off": count[StateOff], "invalid": count[StateInvalid], "rules": rules})
		return nil
	}
	// One event keeps the answers of one: 201, 200 for a repeat, 202 when off, 400 with the fields.
	switch x := results[0]; x.State {
	case StateInvalid:
		code, msg := "invalid_request", "Событие не принято"
		if bySchema[0] {
			code, msg = "invalid_facts", "Факты не подходят под схему типа"
		}
		return invalidFields(code, msg, x.Fields)
	case StateOff:
		httpx.WriteJSON(w, http.StatusAccepted, map[string]any{"state": "off"})
	case StateDup:
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"state": "duplicate", "id": x.ID, "seq": x.Seq})
	default:
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{"state": "created", "id": x.ID, "seq": x.Seq, "rules": rules})
	}
	return nil
}

// event checks what a system sent and makes the envelope of it, for the owner of the token.
func (in emitBody) event(owner string, now time.Time) (Event, []FieldError) {
	var errs []FieldError
	in.ID, in.Type, in.Source = strings.TrimSpace(in.ID), strings.TrimSpace(in.Type), strings.TrimSpace(in.Source)
	if in.ID == "" || len(in.ID) > emitIDMax || strings.IndexFunc(in.ID, unicode.IsControl) >= 0 || !utf8.ValidString(in.ID) {
		errs = append(errs, FieldError{"id", fmt.Sprintf("обязателен: id события у вас, до %d байт, по нему повтор не задваивается", emitIDMax)})
	}
	errs = append(errs, validAPIKind(in.Source, in.Type)...)
	e := Event{Owner: owner, Type: in.Type, Source: in.Source, Ext: in.ID, Via: []string{ViaSDK}}
	if in.OccurredAt != "" {
		at, err := time.Parse(time.RFC3339, in.OccurredAt)
		switch {
		case err != nil:
			errs = append(errs, FieldError{"occurred_at", "время RFC 3339, например 2026-11-27T10:00:00Z"})
		case at.After(now.Add(24 * time.Hour)):
			errs = append(errs, FieldError{"occurred_at", "больше суток в будущем"})
		default:
			e.At = at
		}
	}
	if in.URL != "" {
		if u, err := url.Parse(in.URL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(in.URL) > urlMax {
			errs = append(errs, FieldError{"url", fmt.Sprintf("адрес http(s), до %d символов", urlMax)})
		} else {
			e.URL = in.URL
		}
	}
	if utf8.RuneCountInString(in.Actor) > actorMax {
		errs = append(errs, FieldError{"actor", fmt.Sprintf("до %d символов", actorMax)})
	}
	if len(in.Thread) > threadMax {
		errs = append(errs, FieldError{"thread", fmt.Sprintf("до %d байт", threadMax)})
	}
	e.Actor, e.Thread = strings.TrimSpace(in.Actor), strings.TrimSpace(in.Thread)
	if len(in.Facts) > factsMax {
		errs = append(errs, FieldError{"facts", fmt.Sprintf("не больше %d фактов", factsMax)})
	}
	e.Facts = map[string]string{}
	for _, k := range slices.Sorted(maps.Keys(in.Facts)) {
		f := "facts." + k
		if len(k) > factKey || !factRe.MatchString(k) {
			errs = append(errs, FieldError{f, "имя факта: латиница, цифры и _, с буквы, до 40 символов"})
			continue
		}
		v, ok := in.Facts[k].(string)
		if !ok {
			errs = append(errs, FieldError{f, "факт — строка: число или да/нет пишите строкой"})
			continue
		}
		if utf8.RuneCountInString(v) > factMax {
			errs = append(errs, FieldError{f, fmt.Sprintf("до %d символов: текст в хаб не кладётся", factMax)})
			continue
		}
		e.Facts[k] = v
	}
	return e, errs
}

// jsonProblem says what is wrong with a body in words a sender understands.
func jsonProblem(err error) string {
	msg := err.Error()
	if f, ok := strings.CutPrefix(msg, "json: unknown field "); ok {
		return "лишнее поле " + f + ": конверт — id, type, source, occurred_at, facts, title, url, actor, thread; текст в хаб не кладётся"
	}
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return fmt.Sprintf("поле %s: не тот тип (%s)", te.Field, te.Value)
	}
	return "некорректный JSON"
}

// issueToken is POST /events/tokens {name}: the signed-in person gets a token that only emits events, shown once.
func (b *Bus) issueToken(a *auth.Service) func(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	return func(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
		if pr.Token != nil {
			return errScope
		}
		if ok, wait := b.lim.Allow("emit-token:"+pr.User.ID, 20, time.Hour); !ok {
			return httpx.RateLimited(ratelimit.RetrySeconds(wait))
		}
		var in struct {
			Name  string `json:"name"`
			Rate  int    `json:"rate"`  // events a second; 0: the installation's default
			Burst int    `json:"burst"` // events at once; 0: ten seconds of the rate, at least the default
		}
		if err := httpx.Decode(r, &in); err != nil {
			return err
		}
		if in.Rate < 0 || in.Burst < 0 {
			return httpx.Invalid("rate", "Частота и всплеск — положительные числа")
		}
		token, t, err := a.IssueEmitToken(r, pr, in.Name)
		if err != nil {
			return err
		}
		// Above the installation's ceiling the token gets the ceiling; the answer says what it got.
		lim, err := b.SetTokenLimit(r.Context(), t.ID, pr.User.ID, EmitLimit{Rate: in.Rate, Burst: in.Burst})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusCreated, map[string]any{
			"token": token, "id": t.ID, "name": t.Client, "scopes": []string{auth.ScopeEventsEmit}, "expiresAt": httpx.Time(t.ExpiresAt),
			"limit": lim,
		})
		return nil
	}
}

// limits is GET /events/limits: the installation's default rate of a token, and its ceiling for a hub admin only.
func (b *Bus) limits(w http.ResponseWriter, r *http.Request, pr *auth.Principal) error {
	def, ceil := b.emitLimits()
	out := map[string]any{"default": def, "batch": EmitBatch}
	if pr.Admin && pr.Token == nil {
		out["max"] = ceil
	}
	httpx.WriteJSON(w, http.StatusOK, out)
	return nil
}
