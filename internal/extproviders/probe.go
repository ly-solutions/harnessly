package extproviders

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/credentialhttp"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// CheckTimeout bounds a check of a connection.
const CheckTimeout = 15 * time.Second

// Reasons a check did not pass.
const (
	// CheckUnauthorized: the provider refused the key (401, 403).
	CheckUnauthorized = "unauthorized"
	// CheckUnreachable: the address did not answer (no such host, refused, timed out).
	CheckUnreachable = "unreachable"
	// CheckWrongAPI: the address answers, but not as the chosen kind of API does.
	CheckWrongAPI = "wrong-api"
	// CheckRateLimited: the provider says there were too many requests (429).
	CheckRateLimited = "rate-limited"
	// CheckRejected: the provider answered with another error.
	CheckRejected = "rejected"
)

// Check is how a check of a connection went. It holds neither the key nor the provider's body.
type Check struct {
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
	// Message is the outcome in words for the person.
	Message string `json:"message"`
	Status  int    `json:"status,omitempty"`
	Ms      int64  `json:"ms"`
	// Models are the provider's models when it lists them; empty for one that passes the check without a list (the
	// person then types the model's name).
	Models []Model `json:"models"`
}

// Prober asks a provider for its models.
type Prober struct {
	// Client sends the requests; nil is a client with CheckTimeout that follows no redirect (a redirect would carry the
	// key to the host it points at).
	Client *http.Client
	// Proxy is the account's own HTTP proxy the check goes through ("" for the machine's); used when Client is nil.
	Proxy string
}

// Via is the prober for an account with its own proxy.
func (p *Prober) Via(proxy string) *Prober {
	if proxy == "" || p.Client != nil {
		return p
	}
	return &Prober{Proxy: proxy}
}

func (p *Prober) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: CheckTimeout, Transport: ProxyTransport(p.Proxy),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Headers are the headers a request to a provider of that kind carries.
func Headers(api API, key string) http.Header {
	h := http.Header{"Accept": {"application/json"}}
	if api == APIHiggsfield {
		if key != "" {
			h.Set("Authorization", "Key "+key)
		}
		return h
	}
	if api == APIAnthropic {
		h.Set("anthropic-version", "2023-06-01")
		if key != "" {
			// The compatible vendors read the key from one header or the other.
			h.Set("x-api-key", key)
			h.Set("Authorization", "Bearer "+key)
		}
		return h
	}
	if key != "" {
		h.Set("Authorization", "Bearer "+key)
	}
	return h
}

// Endpoint is the address of a path of the provider's API: an Anthropic-compatible address is the root the vendors
// document (ANTHROPIC_BASE_URL), with or without a trailing /v1; an OpenAI-compatible one already ends with its
// version.
func Endpoint(base string, api API, path string) string {
	base = strings.TrimRight(base, "/")
	if api == APIAnthropic {
		return strings.TrimSuffix(base, "/v1") + "/v1/" + path
	}
	return base + "/" + path
}

func failure(reason string, status int, ms int64) Check {
	msg := map[string]string{
		CheckUnauthorized: locale.Pick("The provider did not accept the key. Check that it is copied whole and still valid.", "Провайдер не принял ключ. Проверьте, что он скопирован целиком и не отозван."),
		CheckUnreachable:  locale.Pick("The address does not answer. Check it for typos and that the machine can reach it.", "Адрес не отвечает. Проверьте, нет ли опечатки и доступен ли он с этой машины."),
		CheckWrongAPI:     locale.Pick("The address answers, but not as this kind of API does. Try the other kind or check the path.", "Адрес отвечает, но не так, как этот тип API. Попробуйте другой тип или проверьте путь в адресе."),
		CheckRateLimited:  locale.Pick("The provider says there are too many requests. Try again in a minute.", "Провайдер говорит, что запросов слишком много. Попробуйте через минуту."),
		CheckRejected:     locale.Pick("The provider answered with an error. Try again later.", "Провайдер ответил ошибкой. Попробуйте позже."),
	}[reason]
	return Check{Reason: reason, Message: msg, Status: status, Ms: ms, Models: []Model{}}
}

func passed(models []Model, status int, ms int64) Check {
	msg := locale.Pick("Connected.", "Подключено.")
	if len(models) == 0 {
		msg = locale.Pick("Connected. The provider gives no list of models: type the model's name yourself.", "Подключено. Списка моделей провайдер не отдаёт: название модели впишите сами.")
	}
	return Check{OK: true, Message: msg, Status: status, Ms: ms, Models: models}
}

func (p *Prober) do(ctx context.Context, method, base, target string, h http.Header, body []byte) (int, []byte, error) {
	status, raw, _, err := p.doHeader(ctx, method, base, target, h, body)
	return status, raw, err
}

func (p *Prober) doHeader(ctx context.Context, method, base, target string, h http.Header, body []byte) (int, []byte, http.Header, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	approved, err := url.Parse(base)
	if err != nil || approved.User != nil {
		return 0, nil, nil, errors.New("invalid provider address")
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	if req.URL.User != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return 0, nil, nil, errors.New("invalid provider address")
	}
	req.Header = h.Clone()
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := credentialhttp.Do(p.client(), req, approved)
	if err != nil {
		return 0, nil, nil, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	return res.StatusCode, raw, res.Header, nil
}

// Check asks the provider at base for its models with key, and says how it went.
func (p *Prober) Check(ctx context.Context, base string, api API, key string) Check {
	return p.check(ctx, base, api, key, true)
}

// A background listing must never fall back to sending a test message.
func (p *Prober) check(ctx context.Context, base string, api API, key string, allowMessage bool) Check {
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	start := time.Now()
	ms := func() int64 { return time.Since(start).Milliseconds() }
	if api == APIHiggsfield {
		return p.checkHiggsfield(ctx, base, key, start)
	}
	h := Headers(api, key)
	status, raw, err := p.do(ctx, http.MethodGet, base, Endpoint(base, api, "models"), h, nil)
	if err != nil {
		return failure(CheckUnreachable, 0, ms())
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return failure(CheckUnauthorized, status, ms())
	case status == http.StatusTooManyRequests:
		return failure(CheckRateLimited, status, ms())
	case status >= 200 && status < 300:
		models, ok := parseModels(raw)
		if !ok {
			return failure(CheckWrongAPI, status, ms())
		}
		return passed(models, status, ms())
	case status >= 500:
		return failure(CheckRejected, status, ms())
	}
	// No list of models at this address (404 and the like). An Anthropic-compatible vendor may have none and still
	// take messages: a message to a model that does not exist is answered with the API's own error by one that speaks
	// it, and with a 401 by one that does not take the key.
	if !allowMessage || api != APIAnthropic {
		return failure(CheckWrongAPI, status, ms())
	}
	body, _ := json.Marshal(map[string]any{"model": "harnessly-check", "max_tokens": 1, "messages": []map[string]string{{"role": "user", "content": "ping"}}})
	status, raw, err = p.do(ctx, http.MethodPost, base, Endpoint(base, api, "messages"), h, body)
	if err != nil {
		return failure(CheckUnreachable, 0, ms())
	}
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return failure(CheckUnauthorized, status, ms())
	case status == http.StatusTooManyRequests:
		return failure(CheckRateLimited, status, ms())
	case status >= 500:
		return failure(CheckRejected, status, ms())
	case speaksAnthropic(raw):
		return passed([]Model{}, status, ms())
	}
	return failure(CheckWrongAPI, status, ms())
}

// listedEfforts reads the optional Anthropic Models API capability. A thinking toggle alone
// declares no effort levels. Unrecognized provider metadata must leave the model usable.
func listedEfforts(raw json.RawMessage) ([]string, bool) {
	var caps struct {
		Effort map[string]json.RawMessage `json:"effort"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &caps) != nil {
		return nil, false
	}
	var supported *bool
	if json.Unmarshal(caps.Effort["supported"], &supported) != nil || supported == nil {
		return nil, false
	}
	if !*supported {
		return nil, true
	}
	var levels []string
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		var choice struct {
			Supported bool `json:"supported"`
		}
		if json.Unmarshal(caps.Effort[level], &choice) == nil && choice.Supported {
			levels = append(levels, level)
		}
	}
	return levels, len(levels) > 0
}

// routerEfforts reads OpenRouter's per-model reasoning metadata ({"supported_efforts":[…],"default_effort":…}): the
// levels a chat may pick and the one the model starts on. A model whose reasoning is only switched on or off, or only
// given a token budget, has no levels to pick, and that is known. No metadata at all: nothing is known.
func routerEfforts(raw json.RawMessage) (levels []string, def string, known bool) {
	var r *struct {
		Supported []string `json:"supported_efforts"`
		Default   string   `json:"default_effort"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &r) != nil || r == nil {
		return nil, "", false
	}
	for _, level := range []string{"low", "medium", "high", "xhigh", "max"} {
		if slices.Contains(r.Supported, level) {
			levels = append(levels, level)
		}
	}
	if slices.Contains(levels, r.Default) {
		def = r.Default
	}
	return levels, def, true
}

// parseModels reads {"data":[{"id":…}]} (OpenAI, Anthropic, OpenRouter) or {"models":[{"id"|"name":…}]}; ok is false
// for anything else.
func parseModels(raw []byte) ([]Model, bool) {
	var doc struct {
		Data []struct {
			ID           string          `json:"id"`
			Capabilities json.RawMessage `json:"capabilities"`
			Reasoning    json.RawMessage `json:"reasoning"`
			DisplayName  string          `json:"display_name"`
			Name         string          `json:"name"`
			Pricing      *struct {
				Prompt     string `json:"prompt"`
				Completion string `json:"completion"`
			} `json:"pricing"`
			modelWindow
		} `json:"data"`
		Models []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			modelWindow
		} `json:"models"`
	}
	if json.Unmarshal(raw, &doc) != nil || (doc.Data == nil && doc.Models == nil) {
		return nil, false
	}
	out := []Model{}
	seen := map[string]bool{}
	add := func(id, label string, window int, capabilities json.RawMessage) *Model {
		id = strings.TrimSpace(id)
		if id == "" || len(id) > MaxModelID || seen[id] || len(out) >= MaxModels {
			return nil
		}
		seen[id] = true
		if label == id || len(label) > MaxModelID {
			label = ""
		}
		if window < 0 || window > MaxWindow {
			window = 0
		}
		m := Model{ID: id, Label: label, Window: window}
		m.Efforts, m.EffortKnown = listedEfforts(capabilities)
		out = append(out, m)
		return &out[len(out)-1]
	}
	for _, m := range doc.Data {
		label := m.DisplayName
		if label == "" {
			label = m.Name
		}
		got := add(m.ID, label, m.window(), m.Capabilities)
		if got == nil {
			continue
		}
		if m.Pricing != nil {
			got.InPrice, got.OutPrice = perMillion(m.Pricing.Prompt), perMillion(m.Pricing.Completion)
		}
		if !got.EffortKnown {
			got.Efforts, got.DefaultEffort, got.EffortKnown = routerEfforts(m.Reasoning)
		}
	}
	for _, m := range doc.Models {
		if m.ID == "" {
			add(m.Name, "", m.window(), nil)
		} else {
			add(m.ID, m.Name, m.window(), nil)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, true
}

// modelWindow is the context window as the vendors list it: context_length (OpenRouter, DeepSeek), context_window
// (Groq), max_context_length, max_model_len (vLLM), top_provider.context_length (OpenRouter's served one).
type modelWindow struct {
	ContextLength    int `json:"context_length"`
	ContextWindow    int `json:"context_window"`
	MaxContextLength int `json:"max_context_length"`
	MaxModelLen      int `json:"max_model_len"`
	TopProvider      *struct {
		ContextLength int `json:"context_length"`
	} `json:"top_provider"`
}

func (w modelWindow) window() int {
	for _, n := range []int{w.ContextLength, w.ContextWindow, w.MaxContextLength, w.MaxModelLen} {
		if n > 0 {
			return n
		}
	}
	if w.TopProvider != nil {
		return w.TopProvider.ContextLength
	}
	return 0
}

// speaksAnthropic: the body is the Anthropic API's error or message.
func speaksAnthropic(raw []byte) bool {
	var doc struct {
		Type  string          `json:"type"`
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return false
	}
	return doc.Type == "error" && len(doc.Error) > 0 || doc.Type == "message"
}

// IsTimeout says whether err is a request that ran out of time.
func IsTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// perMillion is OpenRouter's price of one token (a decimal string, "-1" when it varies) in dollars per million tokens;
// 0 for anything else.
func perMillion(perToken string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(perToken), 64)
	if err != nil || v <= 0 || math.IsInf(v, 0) || v > 1 {
		return 0
	}
	return math.Round(v*1e6*1e4) / 1e4
}
