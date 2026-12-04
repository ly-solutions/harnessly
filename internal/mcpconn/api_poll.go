package mcpconn

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Pollable API operations come from explicitly documented GET paths on the connected account.
var documentedGET = regexp.MustCompile("\\bGET[ \\t]+(/[a-zA-Z0-9._/-]+)(?:\\?([^[:space:];`]+))?")

type pollingAPI struct {
	path, cursor string
}

func apiPolls(srv Server) map[string]pollingAPI {
	guide := srv.Guide
	if guide == "" {
		if entry, found := entryOf(srv); found {
			guide = entry.Guide
		}
	}
	ops := map[string]pollingAPI{}
	for _, match := range documentedGET.FindAllStringSubmatchIndex(guide, -1) {
		end := match[1]
		if end < len(guide) && strings.ContainsRune("{%<>", rune(guide[end])) {
			continue
		}
		path := strings.TrimRight(guide[match[2]:match[3]], ".")
		if path == "/" || strings.HasPrefix(path, "//") || strings.Contains(path, "..") {
			continue
		}
		words := nameWords(path)
		if len(words) == 0 || slices.ContainsFunc(words, func(w string) bool { return slices.Contains(writeVerbs, w) }) {
			continue
		}
		op := pollingAPI{path: path}
		if match[4] >= 0 {
			query, _ := url.ParseQuery(guide[match[4]:match[5]])
			for _, name := range cursorArgs {
				if vals, ok := query[name]; ok && len(vals) > 0 {
					op.cursor = name
					break
				}
			}
		}
		hash := sha256.Sum256([]byte(path))
		ops[fmt.Sprintf("list_api_%x", hash[:6])] = op
	}
	return ops
}

// APIPollTools describes the documented GET operations used by connection scouting.
func APIPollTools(srv Server) []ToolSpec {
	ops := apiPolls(srv)
	names := make([]string, 0, len(ops))
	for name := range ops {
		names = append(names, name)
	}
	slices.Sort(names)
	readOnly := true
	tools := make([]ToolSpec, 0, len(names))
	for _, name := range names {
		op := ops[name]
		props := map[string]any{}
		if op.cursor != "" {
			props[op.cursor] = map[string]string{"type": "string"}
		}
		schema, _ := json.Marshal(map[string]any{"type": "object", "properties": props})
		tools = append(tools, ToolSpec{Name: name, Description: "GET " + op.path, InputSchema: schema, Annotations: &ToolAnnotations{ReadOnlyHint: &readOnly}})
	}
	return tools
}

// CallAPIPoll maps a polling tool back to its documented operation on the exact API account.
func (s *Service) CallAPIPoll(ctx context.Context, srv Server, tool string, arg json.RawMessage) (json.RawMessage, error) {
	op, ok := apiPolls(srv)[tool]
	if !ok || srv.Transport != API {
		return nil, ErrNotFound
	}
	query := map[string]string{}
	if len(arg) > 0 && json.Unmarshal(arg, &query) != nil {
		return nil, ErrBadRequest
	}
	for key := range query {
		if key != op.cursor {
			return nil, ErrBadRequest
		}
	}
	answer, err := s.CallAPIExact(ctx, srv.ID, APIRequest{Method: "GET", Path: op.path, Query: query})
	if err != nil {
		return nil, err
	}
	if answer.Status < 200 || answer.Status >= 300 || !json.Valid(answer.Body) {
		return nil, fmt.Errorf("GET %s did not return JSON records (HTTP %d)", op.path, answer.Status)
	}
	return json.Marshal(map[string]any{"content": []map[string]string{{"type": "text", "text": string(answer.Body)}}})
}
