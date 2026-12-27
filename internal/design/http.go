package design

import (
	"context"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/imagegen"
	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/nodejson"
)

// API answers the library's routes as the previous runtime's dispatcher and handlers did.
type API struct {
	L *Library
	// CommentsWait: a read of the comments may wait for a change. The runtime's own library, which sees
	// every write to it; never a hub's working copy, where a change lands in another copy.
	CommentsWait bool
	// Session: the request carries a page session. CLIToken: it carries the runtime's cli-token.
	Session, CLIToken func(*http.Request) bool
	// Person is the address of the person whose page session made the request ("" when unknown: no session, a
	// session that names no address, the machine agent's own). The owner of what they make.
	Person func(*http.Request) string
	// MachineAgent: the request is the machine agent's own (the access snapshot is taken from nobody else).
	MachineAgent func(*http.Request) bool
	// APIRefusal is the dispatcher's answer to a caller with neither; refused false for anyone else.
	APIRefusal func(*http.Request) (status int, body any, h http.Header, refused bool)
	// UploadFile is the file of a finished chunked upload by its id (nil while none is wired): a kit file too big for one
	// request arrives that way.
	UploadFile func(id string) (path string, ok bool)
	// OpenPane asks the right pane of the chat a tmux session belongs to (and the panes of the chats it was delegated
	// by) to show a design, on a board ("" for the one it shows): as `open design` does, kept with the chat,
	// focused for edits and show, quiet for background controls. Returns the chat ID for live controls, or "" when the pane cannot be asked.
	OpenPane func(session, ref, board string, focus bool) string
	// TellChat puts a comment that calls @harnessly into the chat conv, as a message of the person who wrote
	// it (not the owner's own words); from names them, about says where it was written. Nil while the core does not run.
	TellChat func(ctx context.Context, conv, from, about, text string) error
	// PlatformAPI prefixes the platform's routes.
	PlatformAPI string
	// Launch starts an agent conversation (nil while the core does not run).
	Launch func(LaunchRequest) LaunchResult
	// Terminal reaches an agent's terminal (nil while the core does not run).
	Terminal Terminal
	// Push sends a board to the person's phones: the statuses of the push services, nothing when there was no device.
	Push func(PushRequest) []int
	// AppBase is the platform pages' mount point (a pushed board's link).
	AppBase string
	// OneShot is one tool-less, session-less call of the agent's model (a deck's dictation tidied into notes); nil
	// while none is wired, and the tidy route then answers 503.
	OneShot func(ctx context.Context, prompt string) (string, error)
	// Images draws pictures for a design (nil while none is wired: the image route then answers 503).
	Images *imagegen.Service
	// PublicToken checks the tokens of the public read (design-public).
	PublicToken PublicConfig
	// ShareGate runs the apps' checks of the share trigger before a link to a project is made; it answers the refusal
	// when one blocks, nil to let the link be made (and while no apps are wired).
	ShareGate func(ctx context.Context, project string) *ShareRefusal
	// GuestApp is the built web page (web/dist): the guest page of a link without sign-in is served from it.
	GuestApp  fs.FS
	guestOnce sync.Once
	// guestFiles are the files of GuestApp the guest page needs, read from its manifest on first use.
	guestFiles map[string]bool
	Log        func(level, msg string, err error)
}

// Answer is a route's answer: status, value (JSON, gate.Raw, or nil for no body) and headers.
type Answer struct {
	Status int
	Body   any
	Header http.Header
}

func (a Answer) Split() (int, any, http.Header) { return a.Status, a.Body, a.Header }

// JSON is res.json: the exact bytes with their ETag, 304 when the caller holds them.
func JSON(r *http.Request, status int, v any, h http.Header) Answer {
	s, b, hh := nodejson.Answer(r, status, v, h)
	return Answer{s, b, hh}
}

// Empty is res.status(n).end().
func Empty(status int, h http.Header) Answer { return Answer{Status: status, Header: h} }

func text(status int, msg string) Answer {
	return Answer{Status: status, Body: gate.Raw{ContentType: "text/plain", Body: []byte(msg)}}
}

func noStore() http.Header { return http.Header{"Cache-Control": {"no-store"}} }

func errorBody(msg string) *jsvalue.Object { return jsvalue.NewObject("error", msg) }

const bodyLimit = 1 << 20

// ReadBody parses a request body as the dispatcher did: JSON (an empty body is {}), a form as an object, anything
// else as text; refused is the dispatcher's plain-text answer to a body too large or not JSON.
func ReadBody(r *http.Request) (body any, refused *Answer) { return readBody(r, bodyLimit) }

// readBody is ReadBody with the route's own limit (the dispatcher's is 1mb).
func readBody(r *http.Request, limit int64) (body any, refused *Answer) {
	if r.ContentLength > limit {
		a := text(http.StatusRequestEntityTooLarge, "Body exceeded 1mb limit")
		return nil, &a
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		a := text(http.StatusBadRequest, "Invalid body")
		return nil, &a
	}
	if int64(len(raw)) > limit {
		a := text(http.StatusRequestEntityTooLarge, "Body exceeded 1mb limit")
		return nil, &a
	}
	ct := r.Header.Get("Content-Type")
	if ct == "" {
		ct = "text/plain"
	}
	kind, _, err := mime.ParseMediaType(ct)
	if err != nil || kind == "" {
		kind = strings.ToLower(strings.TrimSpace(strings.Split(ct, ";")[0]))
	}
	s := jscompat.DecodeUTF8(raw)
	switch kind {
	case "application/json", "application/ld+json":
		if len(raw) == 0 {
			return jsvalue.NewObject(), nil
		}
		v, err := jsvalue.Parse([]byte(s))
		if err != nil {
			a := text(http.StatusBadRequest, "Invalid JSON")
			return nil, &a
		}
		return v, nil
	case "application/x-www-form-urlencoded":
		q, _ := url.ParseQuery(s)
		o := jsvalue.NewObject()
		for k, vs := range q {
			if len(vs) == 1 {
				o.Set(k, vs[0])
			} else {
				o.Set(k, jsvalue.StringArray(vs))
			}
		}
		return o, nil
	}
	return s, nil
}

// Fields is the body as an object: destructuring a string or null finds no fields.
func Fields(body any) *jsvalue.Object {
	if o, ok := body.(*jsvalue.Object); ok {
		return o
	}
	return jsvalue.NewObject()
}

// Field is a body field; nil when absent (undefined) or null.
func Field(body *jsvalue.Object, k string) any { return get(body, k) }

// Has is whether a body field is present (not undefined), null included.
func Has(body *jsvalue.Object, k string) bool { return body.Has(k) }

// Query is req.query[k] when it is one string; "" for an absent or repeated key.
func Query(r *http.Request, k string) (string, bool) {
	vs := jscompat.Query(r.URL.RawQuery)[k]
	if len(vs) != 1 {
		return "", false
	}
	return vs[0], true
}

// QueryString is the design routes' queryString: the value when it is one string, else "".
func QueryString(r *http.Request, k string) string {
	v, _ := Query(r, k)
	return v
}

// Guard is the design routes' check: the dispatcher's session-or-token, then a page session, the allowed methods and a
// JSON body for anything but GET. The body is read in between, as the dispatcher read it before the handler ran.
func (a *API) Guard(r *http.Request, methods ...string) (body *jsvalue.Object, refused *Answer) {
	return a.guardLimit(r, bodyLimit, methods...)
}

// guardLimit is Guard for a route that takes a body larger than the dispatcher's 1mb; a body over the limit is refused with
// words (a JSON error the page shows), not the dispatcher's plain text.
func (a *API) guardLimit(r *http.Request, limit int64, methods ...string) (body *jsvalue.Object, refused *Answer) {
	if status, v, h, no := a.APIRefusal(r); no {
		return nil, &Answer{status, v, h}
	}
	raw, bad := readBody(r, limit)
	if bad != nil {
		if limit != bodyLimit && bad.Status == http.StatusRequestEntityTooLarge {
			ans := JSON(r, bad.Status, errorBody(locale.Pick("This is too large to send: make it smaller and try again", "Это слишком большое, чтобы отправить: уменьшите и попробуйте снова")), noStore())
			return nil, &ans
		}
		return nil, bad
	}
	h := noStore()
	if !a.Session(r) {
		ans := JSON(r, http.StatusForbidden, errorBody("Forbidden"), h)
		return nil, &ans
	}
	allowed := false
	for _, m := range methods {
		allowed = allowed || r.Method == m
	}
	if !allowed {
		h.Set("Allow", strings.Join(methods, ", "))
		ans := Empty(http.StatusMethodNotAllowed, h)
		return nil, &ans
	}
	if r.Method != http.MethodGet && !strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "application/json") {
		ans := JSON(r, http.StatusUnsupportedMediaType, errorBody(locale.Pick("application/json is expected", "Ожидается application/json")), h)
		return nil, &ans
	}
	return Fields(raw), nil
}

// CLIGuard is a CLI route's check: open to the dispatcher, the handler wants the cli-token.
func (a *API) CLIGuard(r *http.Request) (body any, refused *Answer) {
	raw, bad := ReadBody(r)
	if bad != nil {
		return nil, bad
	}
	if !a.CLIToken(r) {
		ans := JSON(r, http.StatusForbidden, errorBody("Forbidden"), nil)
		return nil, &ans
	}
	return raw, nil
}

func (a *API) warn(msg string, err error) {
	if a.Log != nil {
		a.Log("warn", msg, err)
	}
}

// PersonOf is the address of the person who made the request, or "" (then the runtime's own person stands for them).
func (a *API) PersonOf(r *http.Request) string {
	if a == nil || a.Person == nil || r == nil {
		return ""
	}
	return a.Person(r)
}

func (a *API) person(r *http.Request) string { return a.PersonOf(r) }

type personKey struct{}

// WithPerson carries the address of the person who made a request into the work it starts (the v2 services take a
// context, not the request): their own section of the access snapshot decides what they may see.
func WithPerson(ctx context.Context, person string) context.Context {
	return context.WithValue(ctx, personKey{}, person)
}

// PersonIn is the person WithPerson put in ctx, or "" (then the runtime's own person stands for them).
func PersonIn(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	p, _ := ctx.Value(personKey{}).(string)
	return p
}
