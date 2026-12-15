// Package workspaceui reads public, operator-supplied contributions for the
// workspace. The same document works with or without a home machine.
package workspaceui

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSize = 64 << 10

// Manifest v1 is data only. Do not copy unknown fields into the page.
type Manifest struct {
	SchemaVersion int                `json:"schemaVersion"`
	Messages      map[string]Message `json:"messages"`
	Rules         []Rule             `json:"rules,omitempty"`
}

type Message struct {
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Actions     []Action `json:"actions"`
}
type Action struct {
	Label string `json:"label"`
	Href  string `json:"href"`
}

// Rule overlays a default for a given language. A rule cannot affect what
// state the person is in or who can approve a machine.
type Rule struct {
	Locale   string             `json:"locale"`
	Messages map[string]Message `json:"messages"`
}

var slotID = regexp.MustCompile(`^[a-z][a-zA-Z0-9.]{0,79}$`)
var localeID = regexp.MustCompile(`^[a-z]{2,3}(-[a-zA-Z0-9]{2,8})*$`)

func safeLink(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && !strings.Contains(raw, "\\") && !strings.ContainsFunc(raw, unicode.IsSpace) && len(raw) <= 2048
}

func validate(messages map[string]Message) error {
	for id, m := range messages {
		if !slotID.MatchString(id) || utf8.RuneCountInString(m.Title) > 120 || utf8.RuneCountInString(m.Description) > 1600 || len(m.Actions) > 2 {
			return fmt.Errorf("invalid message id, text length or action count")
		}
		for _, a := range m.Actions {
			if strings.TrimSpace(a.Label) == "" || utf8.RuneCountInString(a.Label) > 48 || !safeLink(a.Href) {
				return fmt.Errorf("%s: expected a label and an absolute HTTPS link without credentials", id)
			}
		}
	}
	return nil
}

// Parse accepts additive fields within v1. Older clients skip unrecognised
// slots. An invalid document is a deployment error, never a partial policy.
func Parse(data string) (*Manifest, error) {
	if strings.TrimSpace(data) == "" {
		return nil, nil
	}
	if len(data) > maxSize || !utf8.ValidString(data) {
		return nil, fmt.Errorf("expected UTF-8 JSON of at most 64 KiB")
	}
	var m Manifest
	if json.Unmarshal([]byte(data), &m) != nil || m.SchemaVersion != 1 || m.Messages == nil || len(m.Rules) > 32 {
		return nil, fmt.Errorf("expected schemaVersion 1, messages and at most 32 rules")
	}
	if err := validate(m.Messages); err != nil {
		return nil, err
	}
	for _, r := range m.Rules {
		if !localeID.MatchString(r.Locale) || r.Messages == nil {
			return nil, fmt.Errorf("each rule needs a locale and messages")
		}
		if err := validate(r.Messages); err != nil {
			return nil, err
		}
	}
	return &m, nil
}
