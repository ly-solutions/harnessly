// Package hubsdk requests user-approved Hub operations from a Harnessly workspace.
// The local harnessly binary handles machine authentication. No user token is needed.
package hubsdk

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
)

//go:embed catalog.txt
var catalog string

// Catalog lists the supported HTTP methods and path templates.
func Catalog() string { return catalog }

type Call struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

type Result struct {
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body,omitempty"`
}
type Response struct {
	State   string   `json:"state"`
	ID      string   `json:"id,omitempty"`
	URL     string   `json:"url,omitempty"`
	Results []Result `json:"results,omitempty"`
}

var segment = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.-]*$`)

// Validate accepts only literal paths in the catalog. No redirect, credentials,
// arbitrary headers, URL escapes in the path or alternate query interpretations.
func (c Call) Validate() error {
	path, q, _ := strings.Cut(c.Path, "?")
	params, err := url.ParseQuery(q)
	if err != nil || len(c.Path) > 2048 || strings.ContainsAny(c.Path, "#\r\n") {
		return fmt.Errorf("invalid hub path")
	}
	for _, v := range params {
		if len(v) != 1 {
			return fmt.Errorf("duplicate query parameter")
		}
	}
	if path == "/api/v2/machines" && (!segment.MatchString(params.Get("machine")) || len(params) != 1) {
		return fmt.Errorf("supply ?machine=ID")
	}
	if len(c.Body) > 0 && (c.Method == "GET" || !json.Valid(c.Body) || bytes.TrimSpace(c.Body)[0] != '{') {
		return fmt.Errorf("expected a JSON object for a change and no body for GET")
	}
	parts := strings.Split(path, "/")
	for _, line := range strings.Split(strings.TrimSpace(catalog), "\n") {
		fields := strings.Fields(line)
		if !slices.Contains(fields[:len(fields)-1], c.Method) {
			continue
		}
		pattern := strings.Split(fields[len(fields)-1], "/")
		if len(parts) == len(pattern) && slices.EqualFunc(pattern, parts, func(p, s string) bool {
			if strings.HasPrefix(p, "{") {
				return segment.MatchString(s)
			}
			return p == s
		}) {
			return nil
		}
	}
	return fmt.Errorf("unsupported operation: see harnessly hub catalog")
}

// Submit returns a review URL. Give it to the person who requested the actions.
func Submit(ctx context.Context, calls ...Call) (Response, error) {
	raw, err := json.Marshal(calls)
	if err != nil {
		return Response{}, err
	}
	return run(ctx, "batch", string(raw))
}

// ResultFor retrieves the result once. Poll only while State is "pending".
func ResultFor(ctx context.Context, id string) (Response, error) {
	return run(ctx, "result", id)
}

func run(ctx context.Context, op, arg string) (Response, error) {
	var out Response
	cmd := exec.CommandContext(ctx, "harnessly", "hub", op, arg)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		return out, fmt.Errorf("harnessly hub: %w %s", err, stderr.String())
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}
