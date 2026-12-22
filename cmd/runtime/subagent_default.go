package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ly-solutions/harnessly/internal/delegation"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The person's standing mix for the subagents of new chats (internal/delegation/mix.go): a setting of the catalog like any
// other, so an agent's change of it is a card the person agrees to, it is in the journal and can be taken back there.

// subagentDefaultKey is the setting's key, subagentDefaultOff its value when there is no default.
const (
	subagentDefaultKey = "runtime.delegation.subagents"
	subagentDefaultOff = "off"
)

// subagentDefault is the setting's file, <data>/v2/subagent-default.json.
type subagentDefault struct {
	path string
	now  func() time.Time
	// check says why an entry cannot be used, once the chats of this machine are up; the shape alone is checked before.
	check atomic.Pointer[func(delegation.Mix) error]

	mu sync.Mutex
}

type subagentDefaultFile struct {
	// From is when the person first set a default, Unix ms: chats made since follow it, the ones before go on as they were.
	// A change of the default keeps it.
	From int64          `json:"from"`
	Mix  delegation.Mix `json:"mix"`
}

var (
	subagentDefaultMu  sync.Mutex
	subagentDefaultAll = map[string]*subagentDefault{}
)

// subagentDefaultFor is the process's one store of a data folder.
func subagentDefaultFor(dataDir string) *subagentDefault {
	subagentDefaultMu.Lock()
	defer subagentDefaultMu.Unlock()
	if s := subagentDefaultAll[dataDir]; s != nil {
		return s
	}
	s := &subagentDefault{path: filepath.Join(dataDir, "v2", "subagent-default.json"), now: time.Now}
	subagentDefaultAll[dataDir] = s
	return s
}

func (s *subagentDefault) load() (f subagentDefaultFile, err error) {
	raw, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	if err == nil && len(f.Mix) > 0 {
		err = f.Mix.Check()
	}
	if err != nil {
		return subagentDefaultFile{}, err
	}
	return f, nil
}

// mixFor is the default of a chat at the top; nil when there is none or the chat is older than it.
func (s *subagentDefault) mixFor(top wire.Conversation) delegation.Mix {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	if err != nil || int64(top.CreatedAt) < f.From {
		return nil
	}
	return f.Mix
}

// mixValue is a mix as the setting's value.
func mixValue(m delegation.Mix) string {
	if len(m) == 0 {
		return subagentDefaultOff
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func (s *subagentDefault) get() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load()
	return mixValue(f.Mix), err
}

func parseMix(v string) (delegation.Mix, error) {
	if v == subagentDefaultOff {
		return nil, nil
	}
	var m delegation.Mix
	if err := json.Unmarshal([]byte(v), &m); err != nil {
		return nil, errors.New("the value is off or a JSON list of {provider, profile, model, effort, for}")
	}
	return m, m.Check()
}

// refused is why the setting does not take a value; nil when it does.
func (s *subagentDefault) refused(v string) error {
	m, err := parseMix(v)
	if err != nil || m == nil {
		return err
	}
	if mixValue(m) != v {
		return errors.New("write the value as " + mixValue(m))
	}
	if check := s.check.Load(); check != nil {
		return (*check)(m)
	}
	return nil
}

func (s *subagentDefault) set(v string) error {
	m, err := parseMix(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m == nil {
		if err := os.Remove(s.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	was, _ := s.load()
	f := subagentDefaultFile{From: was.From, Mix: m}
	if len(was.Mix) == 0 {
		f.From = s.now().UnixMilli()
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func subagentDefaultItem(s *subagentDefault, section string) settingsctl.Item {
	return settingsctl.Item{Key: subagentDefaultKey, Section: section, Kind: settingsctl.KindText,
		Title: locale.Pick("Models of subagents in new chats", "Модели субагентов в новых чатах"),
		Description: locale.Pick("What the chats an agent delegates run on when the chat has no choice of its own: «off», or a JSON list of {provider, profile, model, effort, for}, the first one the default. An agent sets it with subagent_model (default: true).",
			"На чём работают чаты, которые поручает агент, если в самом чате ничего не задано: «off» или JSON-список {provider, profile, model, effort, for}, первая запись — по умолчанию. Агент задаёт это через subagent_model (default: true)."),
		Get:  s.get,
		Set:  s.set,
		Free: func(v string) bool { return s.refused(v) == nil },
		Why: func(v string) string {
			if err := s.refused(v); err != nil {
				return err.Error()
			}
			return ""
		},
		Label: func(v string) string {
			m, err := parseMix(v)
			switch {
			case err != nil:
				return v
			case m == nil:
				return locale.Pick("not set", "не задано")
			}
			return mixLabel(m)
		}}
}

// mixLabel is a mix as the person reads it on the card and in the journal, the same in every language.
func mixLabel(m delegation.Mix) string {
	out := make([]string, len(m))
	for i, e := range m {
		on := string(e.Provider)
		if e.Profile != "" {
			on = e.Profile
		}
		out[i] = e.Model
		if out[i] == "" {
			out[i] = on
		} else {
			out[i] += " (" + on + ")"
		}
		if e.Effort != "" {
			out[i] += " · " + string(e.Effort)
		}
		if e.For != "" {
			out[i] += " — " + e.For
		}
	}
	return strings.Join(out, "; ")
}

// proposeSubagentDefault asks the person, on a card in the chat, to make mix the default of new chats (nil: to have none).
func proposeSubagentDefault(d deps, title func(conv string) string) func(context.Context, string, delegation.Mix) (string, error) {
	return func(_ context.Context, conv string, mix delegation.Mix) (string, error) {
		svc := settingsCtlOf(d.DataDir)
		if svc == nil {
			return "", errors.New("the settings of this machine do not answer")
		}
		out, err := svc.Propose(subagentDefaultKey, mixValue(mix), "", settingsctl.Actor{Conv: conv, Title: title(conv)})
		if err != nil {
			r := settingsctl.RefusalOf(err)
			if r.Reason == settingsctl.ReasonSame {
				return "The default for new chats is that already.", nil
			}
			if r.Message != "" {
				return "", errors.New(r.Message)
			}
			return "", errors.New(settingsMessage(r.Reason))
		}
		what := "The default for new chats: " + mix.String()
		if len(mix) == 0 {
			what = "No default for new chats"
		}
		if out.State == settingsctl.StateApplied {
			return what + ". It is set.", nil
		}
		return what + ". It waits for the person: they have a card in this chat to agree to it, and until then nothing changes. Tell them.", nil
	}
}
