package delegation

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/timescale"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Which model a delegated chat runs on. The person says it in their own words («на опусе», "k3 through the company
// proxy"), the agent passes the words on, and here they become one model of the machine: a name that fits one model is
// that model, one that fits several or none is refused with the close ones. Nothing is ever picked instead of what was
// asked for: a profile without a key, a provider that does not answer or a name nobody has is a refusal, not another model.

// OwnAccount is what a task's profile says to keep to the CLI's own account when a profile has the model too.
const OwnAccount = "own"

// Profile is a backend profile of an agent CLI and its models.
type Profile struct {
	ID    string
	Label string
	// Note is what the person knows the profile by besides its name: whose it is and how it is paid for.
	Note   string
	Models []wire.AgentModel
	// Blocked is why no chat can start on the profile now, in words; "" when one can.
	Blocked string
	// Unlisted: the profile stands for one that is listed (the default account of a vendor); only the chats that run on
	// it name it.
	Unlisted bool
	// Custom: a provider the person added by address. Its list is the provider's own, in no order of merit, so its first
	// model is no default.
	Custom bool
	// Prefix is what the profile puts before its models' own names («corp--»); it is left out of what a name is matched to.
	Prefix string
}

// option is one model a chat can be started on: of the CLI's own account when profile is nil.
type option struct {
	provider wire.Provider
	profile  *Profile
	model    wire.AgentModel
}

func (o option) blocked() bool { return o.profile != nil && o.profile.Blocked != "" }

// name is how a refusal and a list name the option: what the caller passes back is in it.
func (o option) name() string {
	if o.profile == nil {
		return o.model.ID
	}
	return o.profile.ID + "/" + o.model.ID
}

// plain is the model's own name, without what the profile puts before it.
func (o option) plain() string {
	if o.profile == nil {
		return o.model.ID
	}
	return strings.TrimPrefix(o.model.ID, o.profile.Prefix)
}

// Choice is a model settled on: what the chat is created with.
type Choice struct {
	Provider wire.Provider `json:"provider"`
	// Profile is "" for the CLI's own account; Model is "" for the machine's default there.
	Profile string      `json:"profile,omitempty"`
	Model   string      `json:"model,omitempty"`
	Effort  wire.Effort `json:"effort,omitempty"`
}

// String is the choice in words for the agent and the person.
func (c Choice) String() string {
	name := "default model"
	if c.Model != "" {
		name = c.Model
	}
	if c.Effort != "" {
		name += " · " + string(c.Effort)
	}
	if c.Profile != "" {
		return fmt.Sprintf("%s (%s, profile %s)", name, c.Provider, c.Profile)
	}
	return fmt.Sprintf("%s (%s, its own account)", name, c.Provider)
}

func (c Choice) wire() *wire.Model {
	if c.Model == "" {
		return nil
	}
	m := &wire.Model{ID: c.Model}
	if c.Effort != "" {
		e := c.Effort
		m.Effort = &e
	}
	return m
}

func (s *Service) profilesOf(p wire.Provider) []Profile {
	if s.Profiles == nil {
		return nil
	}
	return s.Profiles(p)
}

// options are the models of the providers: each CLI's own account first, then its profiles in their order.
func (s *Service) options(ps []wire.Provider) []option {
	var out []option
	for _, p := range ps {
		if s.Models != nil {
			for _, m := range s.Models(p) {
				out = append(out, option{provider: p, model: m})
			}
		}
	}
	for _, p := range ps {
		for _, pr := range s.profilesOf(p) {
			if pr.Unlisted {
				continue
			}
			for _, m := range pr.Models {
				out = append(out, option{provider: p, profile: &pr, model: m})
			}
		}
	}
	return out
}

// choose settles what a task runs on. note is what the caller should hear about how the name was read, "" for nothing.
func (s *Service) choose(t Task, caller wire.Conversation) (c Choice, note string, err error) {
	if t.Effort != "" && !slices.Contains(wire.Efforts, t.Effort) {
		return c, "", refuse("bad-request", "effort is one of %s", joinEfforts(wire.Efforts))
	}
	if t.Provider != "" && !slices.Contains(wire.Providers, t.Provider) {
		return c, "", refuse("bad-request", "provider is one of claude, codex, antigravity")
	}
	t.Model, t.Profile = strings.TrimSpace(t.Model), strings.TrimSpace(t.Profile)
	if t.Model == "" && t.Profile == "" {
		if want, _, ok := s.standing(caller); ok {
			return s.chooseStanding(want, t)
		}
		return s.chooseDefault(t, caller)
	}
	if t.Profile != "" && fold(t.Profile) != OwnAccount {
		pr, p, err := s.profileNamed(t.Profile, t.Provider)
		if err != nil {
			return c, "", err
		}
		return s.onProfile(p, pr, t)
	}
	return s.modelNamed(t, caller)
}

// chooseDefault is a task that names neither a model nor a profile, in a chat without a standing choice: the caller's
// own profile and model when it runs on one with the same CLI, else the machine's default for the CLI.
func (s *Service) chooseDefault(t Task, caller wire.Conversation) (Choice, string, error) {
	if t.Provider == "" {
		t.Provider = caller.Provider
	}
	if cur := caller.Model; cur != nil && cur.Profile != "" && caller.Provider == t.Provider {
		if s.Profiles != nil {
			return s.exactly(Choice{Provider: t.Provider, Profile: cur.Profile, Model: cur.ID}, t)
		}
	}
	c := Choice{Provider: t.Provider, Effort: t.Effort}
	if t.Effort == "" {
		return c, "", s.ownReady(t.Provider)
	}
	if s.Models != nil {
		if models := s.Models(t.Provider); len(models) > 0 {
			return s.settle(option{provider: t.Provider, model: models[0]}, t, "")
		}
	}
	return c, "", refuse("bad-request", "name a model to give an effort")
}

// chooseStanding is the chat's standing choice, checked as it is now. It is never replaced: what stops it is said.
func (s *Service) chooseStanding(want Choice, t Task) (Choice, string, error) {
	if t.Provider != "" && t.Provider != want.Provider {
		return Choice{}, "", refuse("standing-model", "the person set every subagent of this chat to %s, which is not a %s one. "+
			"Leave provider out to follow that, or name agent_model as well for an exception the person asked for", want, t.Provider)
	}
	t.Provider = want.Provider
	if t.Effort == "" {
		t.Effort = want.Effort
	}
	c, _, err := s.exactly(want, t)
	if err != nil {
		if r, ok := asRefusal(err); ok {
			err = refuse(r.Code, "%s. The person set every subagent of this chat to %s: tell them, and do not take another model by yourself "+
				"(subagent_model changes or resets it when they say so)", r.Msg, want)
		}
		return c, "", err
	}
	return c, "the standing choice for this chat's subagents", nil
}

// exactly is a choice settled before, by its ids.
func (s *Service) exactly(want Choice, t Task) (Choice, string, error) {
	if want.Profile != "" {
		pr, ok := s.profileByID(want.Provider, want.Profile)
		if !ok {
			return Choice{}, "", refuse("bad-request", "profile %s is not on this machine any more", want.Profile)
		}
		for _, m := range pr.Models {
			if m.ID == want.Model {
				return s.settle(option{provider: want.Provider, profile: &pr, model: m}, t, "")
			}
		}
		return Choice{}, "", refuse("bad-request", "profile %s has no model %q any more", want.Profile, want.Model)
	}
	if want.Model == "" || s.Models == nil {
		return Choice{Provider: want.Provider, Model: want.Model, Effort: t.Effort}, "", s.ownReady(want.Provider)
	}
	for _, m := range s.Models(want.Provider) {
		if m.ID == want.Model {
			return s.settle(option{provider: want.Provider, model: m}, t, "")
		}
	}
	return Choice{}, "", refuse("bad-request", "%s has no model %q here any more", want.Provider, want.Model)
}

func (s *Service) profileByID(p wire.Provider, id string) (Profile, bool) {
	for _, pr := range s.profilesOf(p) {
		if pr.ID == id {
			return pr, true
		}
	}
	return Profile{}, false
}

func (s *Service) providers(p wire.Provider) []wire.Provider {
	if p != "" {
		return []wire.Provider{p}
	}
	return wire.Providers
}

// profileNamed is the profile a name means: its id, else the one whose id and name hold every word of it.
func (s *Service) profileNamed(name string, provider wire.Provider) (Profile, wire.Provider, error) {
	type found struct {
		pr Profile
		p  wire.Provider
	}
	var all, match []found
	for _, p := range s.providers(provider) {
		for _, pr := range s.profilesOf(p) {
			if pr.ID == name {
				return pr, p, nil
			}
			if !pr.Unlisted {
				all = append(all, found{pr, p})
			}
		}
	}
	want := words(name)
	for _, f := range all {
		if fold(f.pr.ID) == fold(name) || fold(f.pr.Label) == fold(name) {
			match = append(match, f)
		}
	}
	if len(match) == 0 {
		for _, f := range all {
			if holds(profileWords(f.pr), want) {
				match = append(match, f)
			}
		}
	}
	// A profile that is set up is what a name shared with one that is not means.
	if ready := slices.DeleteFunc(slices.Clone(match), func(f found) bool { return f.pr.Blocked != "" }); len(ready) > 0 {
		match = ready
	}
	ids := func(fs []found) string {
		if len(fs) == 0 {
			return "none"
		}
		out := make([]string, len(fs))
		for i, f := range fs {
			out[i] = f.pr.ID
		}
		return strings.Join(out, ", ")
	}
	switch len(match) {
	case 1:
		return match[0].pr, match[0].p, nil
	case 0:
		who := "this machine"
		if provider != "" {
			who = string(provider)
		}
		ready := slices.DeleteFunc(all, func(f found) bool { return f.pr.Blocked != "" })
		return Profile{}, "", refuse("bad-request", "%s has no profile %q set up here; it has: %s. list_models shows them with their models", who, name, ids(ready))
	}
	return Profile{}, "", refuse("ambiguous", "%q fits several profiles; name one: %s", name, ids(match))
}

// onProfile is the task's model on a profile: the one it names, or the profile's first.
func (s *Service) onProfile(p wire.Provider, pr Profile, t Task) (Choice, string, error) {
	var all []option
	for _, m := range pr.Models {
		all = append(all, option{provider: p, profile: &pr, model: m})
	}
	if t.Model == "" {
		switch {
		case len(all) == 0:
			return Choice{}, "", refuse("bad-request", "profile %s has no models", pr.ID)
		case pr.Custom && len(all) > 1:
			return Choice{}, "", refuse("ambiguous", "profile %s has %d models and no default; name one with agent_model: %s", pr.ID, len(all), modelIDs(all))
		}
		return s.settle(all[0], t, "")
	}
	found := match(all, t.Model)
	switch len(found) {
	case 1:
		return s.settle(found[0], t, "")
	case 0:
		if near := closest(all, t.Model); len(near) > 0 {
			all = near
		}
		return Choice{}, "", refuse("bad-request", "profile %s has no model %q; it has: %s", pr.ID, t.Model, modelIDs(all))
	}
	return Choice{}, "", refuse("ambiguous", "%q fits several models of profile %s; name one: %s", t.Model, pr.ID, modelIDs(found))
}

// modelNamed is the model a name means among the CLI's own ones and those of the profiles.
func (s *Service) modelNamed(t Task, caller wire.Conversation) (Choice, string, error) {
	own := t.Profile != ""
	if own && t.Model == "" {
		if t.Provider == "" {
			t.Provider = caller.Provider
		}
		return s.chooseDefault(t, wire.Conversation{Provider: t.Provider})
	}
	if s.Models == nil && t.Provider != "" && s.Profiles == nil {
		return Choice{Provider: t.Provider, Model: t.Model, Effort: t.Effort}, "", nil
	}
	// profile/model, as the refusals and the lists write it.
	if id, model, ok := strings.Cut(t.Model, "/"); ok && !own {
		for _, p := range s.providers(t.Provider) {
			if pr, found := s.profileByID(p, id); found {
				t.Model = model
				return s.onProfile(p, pr, t)
			}
		}
	}
	// A chat on a profile keeps to it for the models the profile has.
	if cur := caller.Model; !own && cur != nil && cur.Profile != "" && (t.Provider == "" || t.Provider == caller.Provider) {
		if pr, ok := s.profileByID(caller.Provider, cur.Profile); ok {
			for _, m := range pr.Models {
				if m.ID == t.Model {
					return s.onProfile(caller.Provider, pr, t)
				}
			}
		}
	}
	all := s.options(s.providers(t.Provider))
	if own {
		all = slices.DeleteFunc(all, func(o option) bool { return o.profile != nil })
	}
	found := match(all, t.Model)
	if ready := slices.DeleteFunc(slices.Clone(found), option.blocked); len(ready) > 0 {
		found = ready
	}
	alias, isAlias := familyAlias(all, t.Model)
	if isAlias {
		if len(found) == 0 {
			return s.settle(alias, t, fmt.Sprintf("%q was read as %s, the account's name for the newest model of that family: whether that is the version asked for, the account decides", t.Model, alias.model.ID))
		}
		if !slices.ContainsFunc(found, func(o option) bool { return o.profile == nil && o.provider == alias.provider }) {
			// Only another account lists the very version, while Claude's own has the family: they are paid for differently.
			found = append([]option{alias}, found...)
		}
	}
	if len(found) > 1 && !own {
		// «kimi» is in the names of a profile's models and names the profile itself: its default model then.
		if pr, p, err := s.profileNamed(t.Model, t.Provider); err == nil && !slices.ContainsFunc(found, func(o option) bool { return o.profile == nil || o.profile.ID != pr.ID }) {
			t.Model = ""
			return s.onProfile(p, pr, t)
		}
		// A server of the person's own is a profile of each CLI that runs on it: the caller's CLI is taken.
		if here := slices.DeleteFunc(slices.Clone(found), func(o option) bool { return o.provider != caller.Provider }); len(here) == 1 && here[0].profile != nil &&
			!slices.ContainsFunc(found, func(o option) bool {
				return o.profile == nil || o.plain() != here[0].plain() || o.profile.Label != here[0].profile.Label
			}) {
			found = here
		}
	}
	switch len(found) {
	case 1:
		return s.settle(found[0], t, "")
	case 0:
		return s.profileAsModel(t, all)
	}
	return Choice{}, "", refuse("ambiguous", "%q fits several models: %s. Name one with agent_model (a profile's as profile/model; "+
		"profile: %q keeps to the CLI's own account); if the person's words do not say which, ask them", t.Model, optionNames(found), OwnAccount)
}

// profileAsModel is a name no model has: a profile's («на кими») means its default model; anything else is refused with
// the close names.
func (s *Service) profileAsModel(t Task, all []option) (Choice, string, error) {
	if t.Profile == "" {
		if pr, p, err := s.profileNamed(t.Model, t.Provider); err == nil {
			t.Model = ""
			return s.onProfile(p, pr, t)
		} else if r, ok := asRefusal(err); ok && r.Code == "ambiguous" {
			return Choice{}, "", err
		}
	}
	if near := closest(all, t.Model); len(near) > 0 {
		return Choice{}, "", refuse("bad-request", "no model %q here; close to it: %s. list_models shows them all", t.Model, optionNames(near))
	}
	var own, profiles []option
	for _, o := range all {
		if o.profile == nil {
			own = append(own, o)
		} else if !o.blocked() {
			profiles = append(profiles, o)
		}
	}
	who := "this machine"
	if t.Provider != "" {
		who = string(t.Provider)
	}
	msg := fmt.Sprintf("%s has no model %q here; it has: %s", who, t.Model, modelIDs(own))
	if len(profiles) > 0 {
		msg += "; on a profile (profile/model): " + optionNames(profiles)
	}
	return Choice{}, "", refuse("bad-request", "%s. list_models shows them all", msg)
}

// settle checks that a chat can start on the option with the task's effort.
func (s *Service) settle(o option, t Task, note string) (Choice, string, error) {
	c := Choice{Provider: o.provider, Model: o.model.ID, Effort: t.Effort}
	if o.profile != nil {
		c.Profile = o.profile.ID
		if o.profile.Blocked != "" {
			return Choice{}, "", refuse("not-ready", "%s is there, but profile %s cannot be used now: %s. Tell the person; do not take another model or profile by yourself", o.name(), o.profile.ID, o.profile.Blocked)
		}
		if why := s.accountBlocked(o.provider, true); why != "" {
			return Choice{}, "", refuse("not-ready", "profile %s runs through a CLI that cannot start: %s", o.profile.ID, why)
		}
	} else if err := s.ownReady(o.provider); err != nil {
		return Choice{}, "", err
	}
	if t.Effort != "" && !slices.Contains(o.model.Efforts, t.Effort) {
		if len(o.model.Efforts) == 0 {
			return Choice{}, "", refuse("bad-request", "%s takes no effort; leave it out", o.name())
		}
		return Choice{}, "", refuse("bad-request", "%s takes the efforts %s", o.name(), joinEfforts(o.model.Efforts))
	}
	return c, note, nil
}

func (s *Service) accountBlocked(p wire.Provider, profile bool) string {
	if s.Account == nil {
		return ""
	}
	return s.Account(p, profile)
}

func (s *Service) ownReady(p wire.Provider) error {
	if why := s.accountBlocked(p, false); why != "" {
		return refuse("not-ready", "%s cannot be used now: %s. Tell the person; do not take another model by yourself", p, why)
	}
	return nil
}

// limitNote says that the plan a chat was started on is used up: the chat waits for the reset by itself, so it is no
// refusal, but the person has to hear it.
func (s *Service) limitNote(c Choice) string {
	if s.LimitReset == nil || c.Profile != "" {
		return ""
	}
	at := s.LimitReset(c.Provider)
	if !at.After(s.now()) {
		return ""
	}
	return fmt.Sprintf("the usage limit of %s's own account is used up until %s, so the chat may stand still until then and go on by itself; "+
		"tell the person, and move the work to another model only when they say so", c.Provider, at.UTC().Format("2006-01-02 15:04 UTC"))
}

// reach refuses a profile whose provider does not take requests: a chat on it would only fail on every one. A provider
// that is just slow to answer is no refusal, the caller hears of it in the note.
func (s *Service) reach(ctx context.Context, c Choice) (note string, err error) {
	if s.Reach == nil || c.Profile == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, timescale.Real(reachWait))
	defer cancel()
	why := s.Reach(ctx, c.Profile)
	switch {
	case why == "":
		return "", nil
	case ctx.Err() != nil:
		return fmt.Sprintf("the provider of profile %s did not answer a check within %d seconds; the chat was started all the same, look whether it answers", c.Profile, int(reachWait.Seconds())), nil
	}
	return "", refuse("not-ready", "the provider of profile %s does not take requests now: %s. No chat was started. Tell the person; do not take another model or profile by yourself", c.Profile, why)
}

// reachWait is how long a delegation waits for a profile's provider to answer.
const reachWait = 6 * time.Second

// --- names ---

// spoken are the names people write in Russian for the ones the machine has in Latin.
var spoken = map[string]string{
	"опус": "opus", "соннет": "sonnet", "сонет": "sonnet", "хайку": "haiku", "фейбл": "fable", "фэйбл": "fable", "клод": "claude",
	"кодекс": "codex", "гпт": "gpt", "джипити": "gpt", "сол": "sol", "соль": "sol", "астра": "astra", "терра": "terra", "луна": "luna",
	"квен": "qwen", "квэн": "qwen", "кими": "kimi", "глм": "glm", "грок": "grok", "дипсик": "deepseek", "джемини": "gemini",
	"гемини": "gemini", "мистраль": "mistral", "лама": "llama", "ллама": "llama", "антигравити": "antigravity",
	"макс": "max", "про": "pro", "флеш": "flash", "флэш": "flash", "кодер": "coder", "код": "code", "мини": "mini", "турбо": "turbo",
	"авто": "auto", "свой": "own", "своя": "own", "к": "k",
}

// endings are the case endings a name in Russian takes («на опусе», «соннетом»), longest first.
var endings = []string{"ами", "ом", "ой", "ем", "ах", "е", "а", "у", "ы", "и", "я", "ю"}

func latin(word string) string {
	if l, ok := spoken[word]; ok {
		return l
	}
	for _, end := range endings {
		stem, ok := strings.CutSuffix(word, end)
		if !ok {
			continue
		}
		for _, nominative := range []string{"", "а", "ь"} {
			if l, ok := spoken[stem+nominative]; ok {
				return l
			}
		}
	}
	return word
}

// A version written with dashes in an id (claude-opus-5-6) is the one people write with a dot. A date is no version.
var (
	dashedVersion = regexp.MustCompile(`(^|[^0-9.])([0-9]{1,2})[-_ ]([0-9]{1,2})($|[^0-9.\p{L}])`)
	wordRe        = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)*|\p{L}+`)
)

// words are a name's words in lower case and Latin letters, a version («3.6») one word.
func words(name string) []string {
	name = dashedVersion.ReplaceAllString(strings.ToLower(name), "$1$2.$3$4")
	out := wordRe.FindAllString(name, -1)
	for i, w := range out {
		out[i] = latin(w)
	}
	return out
}

func fold(name string) string { return strings.Join(words(name), " ") }

// brandless is a name without the maker's: «Opus 5.6» is claude-opus-5-6.
func brandless(name string) string {
	return strings.Join(slices.DeleteFunc(words(name), func(w string) bool { return w == "claude" }), " ")
}

func profileWords(p Profile) []string { return append(words(p.ID), words(p.Label)...) }

// holds says whether have has every word of want.
func holds(have, want []string) bool {
	return len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool { return !slices.Contains(have, w) })
}

// holdsStart is holds with a word of four letters or more standing for any that starts with it.
func holdsStart(have, want []string) bool {
	return len(want) > 0 && !slices.ContainsFunc(want, func(w string) bool {
		return !slices.ContainsFunc(have, func(h string) bool { return h == w || len([]rune(w)) >= 4 && strings.HasPrefix(h, w) })
	})
}

// match are the options a name means, by the closest reading any of them has: the id as it is, the same name in another
// writing, every word of it in the model's name, then in the model's and its profile's together.
func match(all []option, name string) []option {
	want, bare := words(name), brandless(name)
	readings := []func(o option) bool{
		func(o option) bool { return o.model.ID == name || o.plain() == name },
		func(o option) bool { return strings.EqualFold(o.plain(), name) },
		func(o option) bool { return bare != "" && brandless(o.plain()) == bare },
		func(o option) bool { return bare != "" && brandless(o.model.Label) == bare },
		func(o option) bool { return holds(modelWords(o), want) },
		func(o option) bool { return o.profile != nil && mixed(o, want, holds) },
		func(o option) bool { return holdsStart(modelWords(o), want) },
		func(o option) bool { return o.profile != nil && mixed(o, want, holdsStart) },
	}
	for i, fits := range readings {
		var out []option
		for _, o := range all {
			if fits(o) {
				out = append(out, o)
			}
		}
		if len(out) == 0 {
			continue
		}
		// The very name on the CLI's own account is that model, whatever a profile calls its own.
		if own := slices.DeleteFunc(slices.Clone(out), func(o option) bool { return o.profile != nil }); i <= 3 && len(own) == 1 {
			return own
		}
		return out
	}
	return nil
}

func modelWords(o option) []string { return append(words(o.plain()), words(o.model.Label)...) }

// mixed says whether the name's words are in the model's and the profile's names together, some of them in the model's
// alone: words that are all the profile's name the profile, not each of its models.
func mixed(o option, want []string, in func(have, want []string) bool) bool {
	prof := profileWords(*o.profile)
	return in(append(modelWords(o), prof...), want) && !in(prof, want)
}

// familyAlias is the alias of the CLI's own account («opus») a full or versioned name of its family means
// (claude-opus-5-5, «опус 5.5»), when the account lists no versions of the family to tell it from.
func familyAlias(all []option, name string) (option, bool) {
	want := words(name)
	for _, o := range all {
		if o.profile != nil || o.provider != wire.ProviderClaude || len(words(o.model.ID)) != 1 || !slices.Contains(want, o.model.ID) {
			continue
		}
		rest := slices.DeleteFunc(slices.Clone(want), func(w string) bool {
			return w == o.model.ID || w == "claude" || w[0] >= '0' && w[0] <= '9'
		})
		versions := slices.ContainsFunc(all, func(x option) bool {
			return x.profile == nil && x.model.ID != o.model.ID && slices.Contains(words(x.model.ID), o.model.ID)
		})
		if len(rest) == 0 && !versions {
			return o, true
		}
	}
	return option{}, false
}

// closeMax is how many names a refusal or a list gives before it says how many more there are.
const closeMax = 12

// closest are the options nearest to a name nobody has: those that share the most words with it, a slip of a letter or
// two aside.
func closest(all []option, name string) []option {
	want := words(name)
	score := func(o option) int {
		have := modelWords(o)
		if o.profile != nil {
			have = append(have, profileWords(*o.profile)...)
		}
		n, named := 0, false
		for _, w := range want {
			if slices.ContainsFunc(have, func(h string) bool { return h == w || slip(h, w) <= len([]rune(w))/4 }) {
				n++
				named = named || w[0] < '0' || w[0] > '9'
			}
		}
		if !named {
			return 0 // a number alone is in the names of unrelated models
		}
		return n
	}
	best := 0
	var out []option
	for _, o := range all {
		switch n := score(o); {
		case n == 0 || n < best:
		case n > best:
			best, out = n, []option{o}
		default:
			out = append(out, o)
		}
	}
	return out
}

// slip is how many letters apart two words are.
func slip(a, b string) int {
	x, y := []rune(a), []rune(b)
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(x); i++ {
		diag := row[0]
		row[0] = i
		for j := 1; j <= len(y); j++ {
			cost := diag
			if x[i-1] != y[j-1] {
				cost++
			}
			diag, row[j] = row[j], min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(y)]
}

func joinNames(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	if n := len(names) - closeMax; n > 0 {
		return strings.Join(names[:closeMax], ", ") + fmt.Sprintf(" and %d more", n)
	}
	return strings.Join(names, ", ")
}

func optionNames(os []option) string {
	names := make([]string, len(os))
	for i, o := range os {
		names[i] = o.name()
		switch {
		case o.profile == nil:
			names[i] += " (provider " + string(o.provider) + ", its own account)"
		case o.blocked():
			names[i] += " (not usable now)"
		}
	}
	return joinNames(names)
}

func modelIDs(os []option) string {
	names := make([]string, len(os))
	for i, o := range os {
		names[i] = o.model.ID
	}
	return joinNames(names)
}

func joinEfforts(es []wire.Effort) string {
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = string(e)
	}
	return strings.Join(out, ", ")
}

// --- the standing choice ---

// standing is the model the person set for every subagent of the chat, or of the chat above that delegated it, and the
// chat it was set in.
func (s *Service) standing(rec wire.Conversation) (Choice, string, bool) {
	if s.Book == nil {
		return Choice{}, "", false
	}
	for range MaxDepth + 1 {
		if p, ok := s.Book.Get(rec.ID); ok && p.Subagents != nil {
			return *p.Subagents, rec.ID, true
		}
		if rec.ParentID == nil {
			break
		}
		up, ok := s.Convs.Record(*rec.ParentID)
		if !ok {
			break
		}
		rec = up
	}
	return Choice{}, "", false
}

// Standing is the choice that holds for the subagents of a chat and the chat it was set in; ok is false when there is none.
func (s *Service) Standing(conv string) (c Choice, at string, ok bool) {
	rec, found := s.Convs.Record(conv)
	if !found {
		return Choice{}, "", false
	}
	return s.standing(rec)
}

// SetStanding makes what the task names the model of every subagent the chat starts from now on.
func (s *Service) SetStanding(callerID string, t Task) (Choice, string, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return Choice{}, "", err
	}
	if strings.TrimSpace(t.Model) == "" && strings.TrimSpace(t.Profile) == "" {
		return Choice{}, "", refuse("bad-request", "name agent_model or profile, or pass reset: true")
	}
	c, note, err := s.choose(t, caller)
	if err != nil {
		return Choice{}, "", err
	}
	s.Book.Update(caller.ID, func(p *Page) { p.Subagents = &c })
	return c, note, nil
}

// ResetStanding forgets the standing choice set in the chat. It reports whether one was set there; one that comes from
// the chat above is that chat's to reset.
func (s *Service) ResetStanding(conv string) bool {
	if p, ok := s.Book.Get(conv); !ok || p.Subagents == nil {
		return false
	}
	s.Book.Update(conv, func(p *Page) { p.Subagents = nil })
	return true
}

// --- the list ---

// listMax is how many models of one account a list names before it asks to be narrowed.
const listMax = 40

// ListModels is what chats can be started on here, in text: every CLI's own account and profiles with their models, what
// cannot be used now and why, and the chat's standing choice. query keeps the models and profiles whose names fit it.
func (s *Service) ListModels(callerID string, provider wire.Provider, query string) (string, error) {
	caller, err := s.caller(callerID)
	if err != nil {
		return "", err
	}
	if provider != "" && !slices.Contains(wire.Providers, provider) {
		return "", refuse("bad-request", "provider is one of claude, codex, antigravity")
	}
	var b strings.Builder
	if c, _, ok := s.standing(caller); ok {
		b.WriteString("Standing choice of the person for every subagent of this chat: " + c.String() + "\n")
	}
	all := s.options(s.providers(provider))
	if query = strings.TrimSpace(query); query != "" {
		want := words(query)
		kept := slices.DeleteFunc(slices.Clone(all), func(o option) bool {
			have := modelWords(o)
			if o.profile != nil {
				have = append(have, profileWords(*o.profile)...)
			}
			return !holdsStart(have, want)
		})
		if len(kept) == 0 {
			if kept = closest(all, query); len(kept) > 0 {
				fmt.Fprintf(&b, "Nothing is called %q; the closest:\n", query)
			}
		}
		if all = kept; len(all) == 0 {
			fmt.Fprintf(&b, "Nothing is called %q or close to it; list_models without query shows everything.\n", query)
			return b.String(), nil
		}
	}
	head, shown := "", 0
	for _, o := range all {
		h := s.accountLine(o)
		if h != head {
			moreLine(&b, shown)
			head, shown = h, 0
			b.WriteString("\n" + h + "\n")
		}
		if shown++; shown <= listMax {
			b.WriteString("- " + modelLine(o) + "\n")
		}
	}
	moreLine(&b, shown)
	b.WriteString("\nPass a model as agent_model (a profile's as profile/model, or with profile). What is marked «not usable» is refused, never replaced.")
	return strings.TrimLeft(b.String(), "\n"), nil
}

func moreLine(b *strings.Builder, shown int) {
	if n := shown - listMax; n > 0 {
		fmt.Fprintf(b, "- and %d more: narrow the list with query\n", n)
	}
}

func (s *Service) accountLine(o option) string {
	if o.profile == nil {
		line := string(o.provider) + ", its own account"
		if why := s.accountBlocked(o.provider, false); why != "" {
			return line + " — not usable now: " + why
		}
		if s.LimitReset != nil {
			if at := s.LimitReset(o.provider); at.After(s.now()) {
				return line + " — usage limit used up until " + at.UTC().Format("2006-01-02 15:04 UTC")
			}
		}
		return line
	}
	line := string(o.provider) + ", profile " + o.profile.ID
	if o.profile.Label != "" {
		line += " «" + o.profile.Label + "»"
	}
	if o.profile.Note != "" {
		line += " (" + o.profile.Note + ")"
	}
	if o.profile.Blocked != "" {
		line += " — not usable now: " + o.profile.Blocked
	}
	return line
}

func modelLine(o option) string {
	line := o.name()
	if l := o.model.Label; l != "" && l != o.model.ID {
		line += " «" + l + "»"
	}
	if len(o.model.Efforts) > 0 {
		line += " · efforts " + joinEfforts(o.model.Efforts)
	}
	if o.model.InPrice > 0 || o.model.OutPrice > 0 {
		line += fmt.Sprintf(" · $%g/$%g per million tokens in/out", o.model.InPrice, o.model.OutPrice)
	}
	return line
}
