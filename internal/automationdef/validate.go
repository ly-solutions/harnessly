package automationdef

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

var (
	identifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:@/+~-]*$`)
	eventType  = regexp.MustCompile(`^[a-zA-Z0-9_][-a-zA-Z0-9_]*(\.[-a-zA-Z0-9_]+)*$`)
	markdown   = goldmark.New(goldmark.WithExtensions(extension.Table))
)

func printable(s string, max int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && strings.TrimSpace(s) != "" &&
		!strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' })
}
func id(s string) bool {
	return len(s) <= maxID && identifier.MatchString(s) && !strings.Contains(s, "..")
}

func safeURL(raw string) bool {
	if !strings.HasPrefix(raw, "https://") && !strings.HasPrefix(raw, "http://") {
		return false
	}
	if !printable(raw, maxURL) || strings.ContainsFunc(raw, unicode.IsSpace) || strings.ContainsAny(raw, "\\<>\"") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Opaque != "" || strings.HasPrefix(u.Hostname(), ".") || strings.Contains(u.Hostname(), "..") {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return false
		}
	}
	return !strings.HasSuffix(u.Host, ":")
}

// Goldmark accepts an open fence through EOF. In a saved brief a missing
// delimiter can hide all subsequent instructions, so require a closing line.
func closedFences(s string) bool {
	var marker byte
	size := 0
	for line := range strings.SplitSeq(s, "\n") {
		trim := strings.TrimLeft(line, " ")
		if len(line)-len(trim) > 3 || len(trim) < 3 || trim[0] != '~' && trim[0] != '`' {
			continue
		}
		count := 1
		for count < len(trim) && trim[count] == trim[0] {
			count++
		}
		if count < 3 {
			continue
		}
		if size == 0 {
			if trim[0] == '`' && strings.Contains(trim[count:], "`") {
				continue
			}
			marker, size = trim[0], count
		} else if trim[0] == marker && count >= size && strings.TrimSpace(trim[count:]) == "" {
			size = 0
		}
	}
	return size == 0
}

func prose(path, s string, max int) error {
	if !printable(s, max) {
		return fmt.Errorf("%s: expected 1–%d printable characters", path, max)
	}
	if !closedFences(s) {
		return fmt.Errorf("%s: unclosed Markdown fence", path)
	}
	src := []byte(s)
	root := markdown.Parser().Parse(text.NewReader(src))
	links, depth := 0, 0
	return ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			depth--
			return ast.WalkContinue, nil
		}
		depth++
		if depth > 16 {
			return ast.WalkStop, fmt.Errorf("%s: Markdown nesting exceeds 16", path)
		}
		var target string
		switch v := n.(type) {
		case *ast.HTMLBlock, *ast.RawHTML, *ast.Image:
			return ast.WalkStop, fmt.Errorf("%s: use Markdown text and links without HTML or embedded images", path)
		case *ast.Link:
			target = string(v.Destination)
		case *ast.AutoLink:
			target = string(v.URL(src))
		default:
			return ast.WalkContinue, nil
		}
		links++
		if links > maxSources || !safeURL(target) {
			return ast.WalkStop, fmt.Errorf("%s: use at most %d absolute HTTP(S) links without credentials", path, maxSources)
		}
		return ast.WalkContinue, nil
	})
}

func refs(path string, values []string, min, max int, valid func(string) bool) error {
	if values == nil || len(values) < min || len(values) > max {
		return fmt.Errorf("%s: expected an array of %d–%d entries", path, min, max)
	}
	seen := map[string]bool{}
	for i, v := range values {
		if seen[v] || !valid(v) {
			return fmt.Errorf("%s[%d]: invalid or duplicate reference", path, i)
		}
		seen[v] = true
	}
	return nil
}

func exact(s string, max int) bool {
	return printable(s, max) && s == strings.TrimSpace(s) && !strings.ContainsAny(s, "*?<>\\\r\n\t") && !slices.Contains(strings.Split(s, "/"), "..")
}
func resource(s string) bool {
	if strings.Contains(s, "..") || strings.Contains(s, "*") || !printable(s, maxURL) {
		return false
	}
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return safeURL(s)
	}
	if key, value, ok := strings.Cut(s, "="); ok {
		switch key {
		case "url":
			return safeURL(value)
		case "id", "chat", "thread", "path", "file_path", "project_id", "project", "ref", "resource":
			s = value
		default:
			return false
		}
	}
	if !exact(s, maxURL) || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.Contains(s, "://") {
		return false
	}
	scheme, _, _ := strings.Cut(strings.ToLower(s), ":")
	switch scheme {
	case "javascript", "data", "file", "vbscript":
		return false
	}
	return true
}

// Validate checks portable syntax only. A missing workflow is a legacy routine.
// The hub must separately authorize each requested operation and event source.
func Validate(w *Workflow) error {
	if w == nil {
		return nil
	}
	if w.Version != 1 {
		return fmt.Errorf("workflow.version must be 1")
	}
	if w.Execution != "" && w.Execution != "agent" && w.Execution != "script" {
		return fmt.Errorf("workflow.execution must be agent or script")
	}
	switch w.Session {
	case "", "fresh", "persistent", "partitioned":
	default:
		return fmt.Errorf("invalid workflow.session")
	}
	if len(w.Steps) < 1 || len(w.Steps) > maxSteps || len(w.Sources) > maxSources || len(w.Grants) > maxGrants {
		return fmt.Errorf("workflow requires 1–%d steps, at most %d sources and %d grants", maxSteps, maxSources, maxGrants)
	}
	if err := prose("workflow.description", w.Description, maxText); err != nil {
		return err
	}
	for _, f := range []struct {
		name, value string
		limit       int
	}{{"format", w.Format, maxDetail}, {"example", w.Example, maxText}, {"onFailure", w.OnFailure, maxDetail}} {
		if f.value != "" {
			if err := prose("workflow."+f.name, f.value, f.limit); err != nil {
				return err
			}
		}
	}
	for i, s := range w.Steps {
		if err := prose(fmt.Sprintf("workflow.steps[%d].title", i), s.Title, maxLabel); err != nil {
			return err
		}
		if err := prose(fmt.Sprintf("workflow.steps[%d].detail", i), s.Detail, maxDetail); err != nil {
			return err
		}
	}
	for i, s := range w.Sources {
		if err := prose(fmt.Sprintf("workflow.sources[%d].label", i), s.Label, maxLabel); err != nil {
			return err
		}
		if !safeURL(s.URL) {
			return fmt.Errorf("workflow.sources[%d].url: expected absolute HTTP(S) URL without credentials", i)
		}
	}
	seen := map[string]bool{}
	for i, g := range w.Grants {
		p := fmt.Sprintf("workflow.grants[%d]", i)
		if !id(g.Connection) || seen[g.Connection] {
			return fmt.Errorf("%s.connection: invalid or duplicate ID", p)
		}
		seen[g.Connection] = true
		if err := refs(p+".tools", g.Tools, 1, maxTools, id); err != nil {
			return err
		}
		if err := refs(p+".resources", g.Resources, 1, maxResources, resource); err != nil {
			return err
		}
	}
	if l := w.Listen; l != nil {
		if !id(l.Connection) {
			return fmt.Errorf("workflow.listen.connection: expected exact connection ID")
		}
		if err := refs("workflow.listen.types", l.Types, 1, maxTypes, func(s string) bool { return len(s) <= maxID && eventType.MatchString(s) }); err != nil {
			return err
		}
		if err := refs("workflow.listen.threads", l.Threads, 1, maxThreads, func(s string) bool { return exact(s, 512) }); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(w)
	if err != nil || len(raw) > maxWorkflowBytes {
		return fmt.Errorf("workflow exceeds %d JSON bytes", maxWorkflowBytes)
	}
	return nil
}

// ValidateModels checks order-independent constraints. Availability depends on
// the account. An empty chain means auto and a single entry is strict.
func ValidateModels(chain []ModelChoice) error {
	if len(chain) > maxModels {
		return fmt.Errorf("modelChain: maximum %d choices", maxModels)
	}
	seen := map[ModelChoice]bool{}
	for i, m := range chain {
		if !slices.Contains(providers, m.Provider) || !id(m.Model) || (m.Effort != "" && (!id(m.Effort) || len(m.Effort) > 32)) || seen[m] {
			return fmt.Errorf("modelChain[%d]: invalid or duplicate choice, use capabilities.models", i)
		}
		seen[m] = true
	}
	return nil
}
