// Package orbatch sends requests to OpenRouter's Batch API (POST /api/v1/batches): about half the price of a call,
// the answer later — minutes usually, a day at most. One batch is one model and one endpoint; its requests go inline
// and come back by custom_id, in any order; the cost is known for the whole batch only.
//
// Used by the hub (the filter of muted chats) and by evals that run a whole labelled set at once.
//
//	c := orbatch.Client{Key: func(context.Context) (string, error) { return key, nil }}
//	id, err := c.Submit(ctx, model, orbatch.ChatCompletions, reqs)   // later: c.Get, c.Results
//	res, usage, err := c.Run(ctx, model, orbatch.ChatCompletions, reqs, 15*time.Minute) // or wait for it
package orbatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ChatCompletions is the endpoint of chat requests.
const ChatCompletions = "/v1/chat/completions"

// The statuses of a batch.
const (
	Validating = "validating"
	InProgress = "in_progress"
	Finalizing = "finalizing"
	Completed  = "completed"
	Failed     = "failed"
	Expired    = "expired"
	Cancelled  = "cancelled"
)

// ErrNotDone is Run's error when the batch did not finish in time; the batch goes on, its id is in the error.
var ErrNotDone = errors.New("the batch did not finish in time")

// Request is one request of a batch: its body is what the endpoint takes in a single call.
type Request struct {
	CustomID string         `json:"custom_id"`
	Body     map[string]any `json:"body"`
}

// Usage is what a batch spent.
type Usage struct {
	PromptTokens     int64   `json:"prompt_tokens"`
	CompletionTokens int64   `json:"completion_tokens"`
	Cost             float64 `json:"cost"`
}

// Batch is a batch's state.
type Batch struct {
	ID            string `json:"id"`
	Status        string `json:"status"`
	RequestCounts struct {
		Total     int `json:"total"`
		Completed int `json:"completed"`
		Failed    int `json:"failed"`
	} `json:"request_counts"`
	Usage Usage `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Done is a final status.
func (b Batch) Done() bool {
	switch b.Status {
	case Completed, Failed, Expired, Cancelled:
		return true
	}
	return false
}

// Result is the answer to one request.
type Result struct {
	CustomID string `json:"custom_id"`
	Response *struct {
		StatusCode int             `json:"status_code"`
		Body       json.RawMessage `json:"body"`
	} `json:"response,omitempty"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// Text is the answer's text of a chat request; an error when the request failed.
func (r Result) Text() (string, error) {
	if r.Error != nil {
		return "", errors.New(r.Error.Message)
	}
	if r.Response == nil {
		return "", errors.New("no response")
	}
	var body struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if r.Response.StatusCode >= 300 || json.Unmarshal(r.Response.Body, &body) != nil || len(body.Choices) == 0 {
		return "", fmt.Errorf("status %d: %.200s", r.Response.StatusCode, r.Response.Body)
	}
	return body.Choices[0].Message.Content, nil
}

// Client talks to the Batch API.
type Client struct {
	// BaseURL is https://openrouter.ai/api by default; a test points it at its own server.
	BaseURL string
	Key     func(ctx context.Context) (string, error)
	HTTP    *http.Client
	// Poll is how often Run asks for the state (30 s by default).
	Poll time.Duration
}

func (c Client) base() string {
	if c.BaseURL != "" {
		return strings.TrimRight(c.BaseURL, "/")
	}
	return "https://openrouter.ai/api"
}

func (c Client) do(ctx context.Context, method, path string, in, out any) (int, error) {
	if c.Key == nil {
		return 0, errors.New("no OpenRouter key")
	}
	key, err := c.Key(ctx)
	if err != nil {
		return 0, err
	}
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return 0, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: time.Minute}
	}
	res, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if res.StatusCode >= 300 {
		return res.StatusCode, fmt.Errorf("openrouter batch %s %d: %.300s", path, res.StatusCode, raw)
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return res.StatusCode, fmt.Errorf("openrouter batch %s: %w", path, err)
		}
	}
	return res.StatusCode, nil
}

// Submit sends a batch and gives its id.
func (c Client) Submit(ctx context.Context, model, endpoint string, reqs []Request) (string, error) {
	if len(reqs) == 0 {
		return "", errors.New("an empty batch")
	}
	// The API wants `requests` last: a struct keeps the order of its fields.
	in := struct {
		Endpoint         string    `json:"endpoint"`
		Model            string    `json:"model"`
		CompletionWindow string    `json:"completion_window"`
		Requests         []Request `json:"requests"`
	}{endpoint, model, "24h", reqs}
	var b Batch
	if _, err := c.do(ctx, http.MethodPost, "/v1/batches", in, &b); err != nil {
		return "", err
	}
	if b.ID == "" {
		return "", errors.New("openrouter batch: no id")
	}
	return b.ID, nil
}

// Get reads a batch's state.
func (c Client) Get(ctx context.Context, id string) (Batch, error) {
	var b Batch
	_, err := c.do(ctx, http.MethodGet, "/v1/batches/"+url.PathEscape(id), nil, &b)
	return b, err
}

// Results reads all the answers of a finished batch.
func (c Client) Results(ctx context.Context, id string) (map[string]Result, error) {
	out := map[string]Result{}
	cursor := ""
	for {
		q := "?limit=1000"
		if cursor != "" {
			q += "&cursor=" + url.QueryEscape(cursor)
		}
		var page struct {
			Data       []Result `json:"data"`
			HasMore    bool     `json:"has_more"`
			NextCursor string   `json:"next_cursor"`
		}
		if _, err := c.do(ctx, http.MethodGet, "/v1/batches/"+url.PathEscape(id)+"/results"+q, nil, &page); err != nil {
			return nil, err
		}
		for _, r := range page.Data {
			out[r.CustomID] = r
		}
		if !page.HasMore || page.NextCursor == "" {
			return out, nil
		}
		cursor = page.NextCursor
	}
}

// Run sends a batch and waits for it, up to wait: the answers by custom_id and what it spent. When it does not finish
// in time the error wraps ErrNotDone and names the batch, which goes on.
func (c Client) Run(ctx context.Context, model, endpoint string, reqs []Request, wait time.Duration) (map[string]Result, Usage, error) {
	id, err := c.Submit(ctx, model, endpoint, reqs)
	if err != nil {
		return nil, Usage{}, err
	}
	return c.Wait(ctx, id, wait)
}

// Wait waits for a batch sent before.
func (c Client) Wait(ctx context.Context, id string, wait time.Duration) (map[string]Result, Usage, error) {
	poll := c.Poll
	if poll <= 0 {
		poll = 30 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		b, err := c.Get(ctx, id)
		if err == nil && b.Done() {
			if b.Status != Completed {
				msg := b.Status
				if b.Error != nil {
					msg += ": " + b.Error.Message
				}
				return nil, b.Usage, fmt.Errorf("openrouter batch %s %s", id, msg)
			}
			res, err := c.Results(ctx, id)
			return res, b.Usage, err
		}
		if time.Now().Add(poll).After(deadline) {
			return nil, Usage{}, fmt.Errorf("%w: %s", ErrNotDone, id)
		}
		select {
		case <-ctx.Done():
			return nil, Usage{}, ctx.Err()
		case <-time.After(poll):
		}
	}
}

// Cancel stops a batch that is no longer wanted (OpenRouter cancels batches of some providers only; an error then).
func (c Client) Cancel(ctx context.Context, id string) error {
	_, err := c.do(ctx, http.MethodPost, "/v1/batches/"+url.PathEscape(id)+"/cancel", nil, nil)
	return err
}
