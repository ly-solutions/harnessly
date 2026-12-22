package delegation

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/wire"
)

// The standing choice for the subagents of a chat: what the person said once («subagents on Astra, the heavy work on Opus
// through the proxy, small things on Qwen») and does not repeat per task. One model, or a short mix in the person's order:
// the agent takes an entry by the words on what it is for, the first one when it names none. Every entry is a model settled
// when it was set, and none is ever put in place of another without a word: the one that cannot be used is refused with the
// others named, and the agent's next pick is its own and said.

// MixMax is how many entries a mix has at most, ForMax how long the words of one are.
const (
	MixMax = 6
	ForMax = 120
)

// Entry is a model of a mix and what the person wants it for, in their words.
type Entry struct {
	Choice
	For string `json:"for,omitempty"`
}

func (e Entry) String() string {
	if e.For == "" {
		return e.Choice.String()
	}
	return e.Choice.String() + " for «" + e.For + "»"
}

// Mix is the standing choice: its entries in the person's order, the first one the default.
type Mix []Entry

func (m Mix) String() string {
	if len(m) == 1 {
		return m[0].String()
	}
	out := make([]string, len(m))
	for i, e := range m {
		out[i] = fmt.Sprintf("%d. %s", i+1, e)
	}
	return strings.Join(out, "; ")
}

// Check is the shape of a mix: what a mix read back from the settings has to have.
func (m Mix) Check() error {
	if len(m) == 0 || len(m) > MixMax {
		return refuse("bad-request", "a mix has 1 to %d entries", MixMax)
	}
	for i, e := range m {
		switch {
		case !slices.Contains(wire.Providers, e.Provider) || e.Effort != "" && !slices.Contains(wire.Efforts, e.Effort):
			return refuse("bad-request", "entry %d: provider is one of claude, codex, antigravity, effort one of %s", i+1, joinEfforts(wire.Efforts))
		case e.Model == "" && e.Profile != "":
			return refuse("bad-request", "entry %d names no model of profile %s", i+1, e.Profile)
		case len([]rune(e.For)) > ForMax:
			return refuse("bad-request", "entry %d: the words on what it is for are %d characters at most", i+1, ForMax)
		case e.For == "" && i > 0:
			return refuse("bad-request", "entry %d (%s) does not say what it is for: every entry after the first needs the person's words in for", i+1, e.Choice)
		}
	}
	return nil
}

// standing is the mix that holds for the subagents of a chat: its own, else that of the chat above that delegated it, else
// the person's default. at is the chat it was set in, "" for the default.
func (s *Service) standing(rec wire.Conversation) (mix Mix, at string, ok bool) {
	if s.Book == nil {
		return nil, "", false
	}
	for range MaxDepth + 1 {
		if p, ok := s.Book.Get(rec.ID); ok {
			if len(p.Subagents) > 0 {
				return p.Subagents, rec.ID, true
			}
			if p.NoDefault {
				return nil, "", false
			}
		}
		if rec.ParentID == nil {
			break
		}
		up, ok := s.Convs.Record(*rec.ParentID)
		if !ok {
			return nil, "", false
		}
		rec = up
	}
	if s.DefaultMix != nil {
		mix = s.DefaultMix(rec)
	}
	return mix, "", len(mix) > 0
}

// Standing is the mix that holds for the subagents of a chat, and the chat it was set in ("" for the person's default); ok
// is false when there is none.
func (s *Service) Standing(conv string) (mix Mix, at string, ok bool) {
	rec, found := s.Convs.Record(conv)
	if !found {
		return nil, "", false
	}
	return s.standing(rec)
}

// Resolve settles every entry of a mix as delegate_task would now. A refusal names the entry it is about.
func (s *Service) Resolve(callerID string, tasks []Task) (Mix, []string, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return nil, nil, err
	}
	if len(tasks) == 0 || len(tasks) > MixMax {
		return nil, nil, refuse("bad-request", "a mix has 1 to %d entries", MixMax)
	}
	mix, notes := make(Mix, 0, len(tasks)), []string(nil)
	for i, t := range tasks {
		c, note, err := Choice{}, "", error(refuse("bad-request", "name agent_model or profile, or pass reset: true"))
		if strings.TrimSpace(t.Model) != "" || strings.TrimSpace(t.Profile) != "" {
			c, note, err = s.settledEntry(t, caller)
		}
		if err != nil {
			if r, ok := asRefusal(err); ok && len(tasks) > 1 {
				err = refuse(r.Code, "entry %d (%s): %s. Nothing was set", i+1, entryWords(t), r.Msg)
			}
			return nil, nil, err
		}
		if note != "" {
			notes = append(notes, note)
		}
		mix = append(mix, Entry{Choice: c, For: strings.Join(strings.Fields(t.For), " ")})
	}
	if err := mix.Check(); err != nil {
		return nil, nil, err
	}
	return mix, notes, nil
}

// settledEntry is the model a task names, checked, with the standing choice left aside.
func (s *Service) settledEntry(t Task, caller wire.Conversation) (Choice, string, error) {
	t.Model, t.Profile = strings.TrimSpace(t.Model), strings.TrimSpace(t.Profile)
	if t.Provider != "" && !slices.Contains(wire.Providers, t.Provider) || t.Effort != "" && !slices.Contains(wire.Efforts, t.Effort) {
		return Choice{}, "", refuse("bad-request", "provider is one of claude, codex, antigravity, effort one of %s", joinEfforts(wire.Efforts))
	}
	return s.named(t, caller)
}

// lookNow is what the person should hear about the entries of a mix just set: a limit that is used up, a provider that
// does not take requests now. It stops nothing: a delegation looks again.
func (s *Service) lookNow(ctx context.Context, mix Mix) []string {
	said := make([]string, len(mix))
	var wg sync.WaitGroup
	for i, e := range mix {
		if said[i] = s.limitNote(e.Choice); said[i] != "" || e.Profile == "" ||
			slices.ContainsFunc(mix[:i], func(x Entry) bool { return x.Profile == e.Profile }) {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			note, err := s.reach(ctx, e.Choice)
			if err != nil {
				note = fmt.Sprintf("the provider of profile %s does not take requests now", e.Profile)
			}
			said[i] = note
		}()
	}
	wg.Wait()
	var out []string
	for i, note := range said {
		if note != "" {
			out = append(out, fmt.Sprintf("entry %d: %s", i+1, note))
		}
	}
	return out
}

func entryWords(t Task) string {
	name := strings.TrimSpace(t.Profile + " " + t.Model)
	if t.For != "" {
		name += " for «" + t.For + "»"
	}
	return name
}

// Usable checks a mix settled before, by its ids, as it is now. A refusal names the entry it is about.
func (s *Service) Usable(mix Mix) error {
	if err := mix.Check(); err != nil {
		return err
	}
	for i, e := range mix {
		if _, _, err := s.exactly(e.Choice, Task{Provider: e.Provider, Effort: e.Effort}); err != nil {
			why := err.Error()
			if r, ok := asRefusal(err); ok {
				why = strings.TrimSuffix(r.Msg, noSwap)
			}
			return refuse("not-ready", "entry %d (%s): %s", i+1, e, why)
		}
	}
	return nil
}

// SetStanding makes the mix the one of every subagent the chat starts from now on.
func (s *Service) SetStanding(callerID string, tasks ...Task) (Mix, []string, error) {
	mix, notes, err := s.Resolve(callerID, tasks)
	if err != nil {
		return nil, nil, err
	}
	s.Book.Update(callerID, func(p *Page) { p.Subagents = mix })
	return mix, notes, nil
}

// ResetStanding takes back what holds for the chat: its own mix, or, when it has none, the person's default for this chat
// alone. It reports whether there was one; a mix of the chat above is that chat's to reset.
func (s *Service) ResetStanding(conv string) bool {
	_, at, ok := s.Standing(conv)
	if !ok || at != "" && at != conv {
		return false
	}
	s.Book.Update(conv, func(p *Page) {
		p.Subagents = nil
		p.NoDefault = at == "" || p.NoDefault
	})
	return true
}

// fromMix is the entry of the standing mix a task takes; ok is false when it takes none (there is no mix, or the task names
// a model that is not in it: an exception the person asked for).
func (s *Service) fromMix(t Task, caller wire.Conversation) (mix Mix, i int, ok bool, err error) {
	mix, _, ok = s.standing(caller)
	pick := strings.TrimSpace(t.Entry)
	switch {
	case pick != "" && !ok:
		return nil, 0, false, refuse("bad-request", "this chat has no standing mix to take %q from; name agent_model instead", pick)
	case !ok:
		return nil, 0, false, nil
	case pick != "" && (t.Model != "" || t.Profile != ""):
		return nil, 0, false, refuse("bad-request", "either mix_entry or a model, not both")
	case pick != "":
		i, err = s.entryNamed(mix, pick)
		return mix, i, err == nil, err
	case t.Model == "" && t.Profile == "":
		return mix, 0, true, nil
	case len(mix) == 1 || t.Profile != "":
		return nil, 0, false, nil
	}
	// «opus» in a chat whose mix has Opus through the proxy is that one, not the one of another account.
	found := s.entriesOf(mix, t.Model, t.Provider)
	switch len(found) {
	case 0:
		return nil, 0, false, nil
	case 1:
		return mix, found[0], true, nil
	}
	return nil, 0, false, refuse("ambiguous", "%q fits several entries of the standing mix; name one with mix_entry: %s", t.Model, mix)
}

// entryNamed is the entry a pick means: its number, the words on what it is for, or its model.
func (s *Service) entryNamed(mix Mix, pick string) (int, error) {
	if n, err := strconv.Atoi(pick); err == nil {
		if n >= 1 && n <= len(mix) {
			return n - 1, nil
		}
		return 0, refuse("bad-request", "the standing mix has no entry %d: %s", n, mix)
	}
	for _, fits := range []func(e Entry) bool{
		func(e Entry) bool { return e.For != "" && fold(e.For) == fold(pick) },
		func(e Entry) bool { return holdsStart(words(e.For), words(pick)) },
	} {
		var found []int
		for i, e := range mix {
			if fits(e) {
				found = append(found, i)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
	}
	if found := s.entriesOf(mix, pick, ""); len(found) == 1 {
		return found[0], nil
	}
	return 0, refuse("bad-request", "%q is not one entry of the standing mix; name its number: %s", pick, mix)
}

// entriesOf are the entries whose model a name means.
func (s *Service) entriesOf(mix Mix, name string, p wire.Provider) []int {
	opts := make([]option, len(mix))
	for i, e := range mix {
		opts[i] = option{provider: e.Provider, model: wire.AgentModel{ID: e.Model}}
		all := []wire.AgentModel(nil)
		if e.Profile != "" {
			pr, ok := s.profileByID(e.Provider, e.Profile)
			if !ok {
				pr = Profile{ID: e.Profile}
			}
			opts[i].profile, all = &pr, pr.Models
		} else if s.Models != nil {
			all = s.Models(e.Provider)
		}
		if k := slices.IndexFunc(all, func(m wire.AgentModel) bool { return m.ID == e.Model }); k >= 0 {
			opts[i].model = all[k]
		}
	}
	found := match(opts, name)
	var out []int
	for i, o := range opts {
		if (p == "" || o.provider == p) && slices.ContainsFunc(found, func(f option) bool { return f.provider == o.provider && f.name() == o.name() }) {
			out = append(out, i)
		}
	}
	return out
}

// chooseEntry is an entry of the standing mix, checked as it is now. It is never replaced: what stops it is said, with the
// other entries for the agent to choose from.
func (s *Service) chooseEntry(mix Mix, i int, t Task) (Choice, string, error) {
	want := mix[i].Choice
	if t.Provider != "" && t.Provider != want.Provider {
		return Choice{}, "", refuse("standing-model", "the person set the subagents of this chat to %s, and %s is not a %s one. "+
			"Leave provider out to follow that, or name agent_model as well for an exception the person asked for", mix, want.Model, t.Provider)
	}
	t.Provider = want.Provider
	if t.Effort == "" {
		t.Effort = want.Effort
	}
	c, _, err := s.exactly(want, t)
	if err != nil {
		return c, "", s.entryRefused(mix, i, err)
	}
	if len(mix) == 1 {
		return c, "the standing choice for this chat's subagents", nil
	}
	if at := s.limitedUntil(c); !at.IsZero() && slices.ContainsFunc(mix, func(e Entry) bool { return s.entryState(e) == "" }) {
		return Choice{}, "", s.entryRefused(mix, i, refuse("limited", "the usage limit of %s's own account is used up until %s", c.Provider, at.UTC().Format("2006-01-02 15:04 UTC")))
	}
	note := fmt.Sprintf("entry %d of the chat's standing mix, %s", i+1, mix[i])
	if t.Entry == "" && t.Model == "" {
		note += "; none was named, so the first one (mix_entry names another)"
	}
	return c, note, nil
}

// entryState is what keeps an entry from being used now, in a few words; "" for nothing.
func (s *Service) entryState(e Entry) string {
	if _, _, err := s.exactly(e.Choice, Task{Provider: e.Provider, Effort: e.Effort}); err != nil {
		return "cannot be used now"
	}
	if at := s.limitedUntil(e.Choice); !at.IsZero() {
		return "its limit is used up until " + at.UTC().Format("2006-01-02 15:04 UTC")
	}
	return ""
}

// entryRefused is a refusal about an entry of the mix with what the agent may do next.
func (s *Service) entryRefused(mix Mix, i int, err error) error {
	r, ok := asRefusal(err)
	if !ok {
		return err
	}
	why := strings.TrimSuffix(r.Msg, noSwap)
	if len(mix) == 1 {
		return refuse(r.Code, "%s. The person set every subagent of this chat to %s: tell them, and do not take another model by yourself "+
			"(subagent_model changes or resets it when they say so)", why, mix[0].Choice)
	}
	var others []string
	for k, e := range mix {
		if k == i {
			continue
		}
		line := fmt.Sprintf("%d. %s", k+1, e)
		if state := s.entryState(e); state != "" {
			line += " (" + state + ")"
		}
		others = append(others, line)
	}
	return refuse(r.Code, "%s. No chat was started: this is entry %d of the standing mix, %s. Its other entries: %s. "+
		"You may take one of them with mix_entry, and then tell the person which and why; take nothing outside the mix by yourself", why, i+1, mix[i], strings.Join(others, "; "))
}

// Default asks the person to make the mix (nil: none) the one of new chats, and says in words what became of it.
func (s *Service) Default(ctx context.Context, callerID string, mix Mix) (string, error) {
	if s.SetDefaultMix == nil {
		return "", refuse("unavailable", "this machine keeps no default for new chats")
	}
	return s.SetDefaultMix(ctx, callerID, mix)
}
