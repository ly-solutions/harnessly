package extproviders

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// The person's list of API accounts as the hub's safe keeps it (sys/providers), and how it is merged with a machine's
// registry. Everything here is a pure function of the two; shared.go asks the hub and the safe.

// ListVersion is the version of the list this code writes. A list of a later one is left untouched.
const ListVersion = 2

const (
	// MaxList is how big a list is written: the safe takes 64 KiB.
	MaxList = 60 << 10
	// maxPlainModels is how many models travel as bare ids. An account with more is asked for them where it arrives.
	maxPlainModels = 64
	// removedKeep is how long a removal is remembered: a machine that was off longer than that brings the account back.
	removedKeep = 180 * 24 * time.Hour
)

var (
	// ErrListNewer: the list was written by a later version of harnessly.
	ErrListNewer = errors.New("extproviders: the list in the hub is of a later version")
	// ErrListBad: what lies in the hub is no list of accounts.
	ErrListBad = errors.New("extproviders: the list in the hub cannot be read")
	// ErrListBig: the list does not fit the hub's safe.
	ErrListBig = errors.New("extproviders: the list is too big for the hub's safe")
	// ErrUnreadable: this machine's registry cannot be read, so nothing is told of it.
	ErrUnreadable = errors.New("extproviders: the accounts of this machine cannot be read")
)

// Why an account stays on its machine, beside the reasons of a refusal (ReasonSecretUnbound, ReasonNoSecret,
// ReasonSubscriptionToken).
const (
	// StayLocal: a server of this machine or of a network, or one without https.
	StayLocal = "local"
	StayProxy = "proxy"
	// StayVariable: a variable of the launch that sends requests elsewhere, or may hold a secret.
	StayVariable = "variable"
	// StayPath: a variable names a file of this machine.
	StayPath = "path"
	// StayVault: a secret is a vault: reference, which other machines may not read.
	StayVault = "vault"
	// StayKeyHere: a secret it names is in this machine's file only.
	StayKeyHere = "key-here"
	// StayKeyLost: a secret of it cannot be read here, or the safe does not take it.
	StayKeyLost = "key-unreadable"
	// StayProjects: a secret of it is limited to some projects, and an account is of none.
	StayProjects = "secret-projects"
	// StayPrivate: it was here before the machine was this person's.
	StayPrivate = "private"
	// StayCopy: it was imported from a machine that has not put its accounts into the list yet.
	StayCopy = "copy"
	// WaitName: this machine has another secret under the name of the entry's key, and goes on using its own.
	WaitName = "name-here"
	// WaitBad: the entry in the list is not one this version understands.
	WaitBad = "bad-entry"
)

// Account is one account of the list. Key and SecretEnv name secrets of the safe; no value is here.
type Account struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	API       API      `json:"api"`
	BaseURL   string   `json:"baseUrl"`
	Preset    string   `json:"preset,omitempty"`
	Key       string   `json:"key,omitempty"`
	Env       []string `json:"env,omitempty"`
	SecretEnv []string `json:"secretEnv,omitempty"`
	Models    []Model  `json:"models,omitempty"`
	Default   bool     `json:"default,omitempty"`
	CreatedAt int64    `json:"createdAt"`
	UpdatedAt int64    `json:"updatedAt"`
}

// List is the person's list.
type List struct {
	Version  int              `json:"version"`
	Accounts []Account        `json:"accounts"`
	Removed  map[string]int64 `json:"removed,omitempty"`
	// legacy: it was read from the bare array of before, whose entries have no dates.
	legacy bool
}

func (l List) find(id string) *Account {
	for i := range l.Accounts {
		if l.Accounts[i].ID == id {
			return &l.Accounts[i]
		}
	}
	return nil
}

// entryOf is the entry an account here had, by the ids it could have there and the moment it was made; nil for none.
func (l List) entryOf(p Provider) *Account {
	for i := range l.Accounts {
		a := &l.Accounts[i]
		if a.CreatedAt != 0 && a.CreatedAt == p.CreatedAt && (a.ID == p.ID || a.ID == p.SharedID || copyID(a.ID) == p.ID || a.ID == apartID(p)) {
			return a
		}
	}
	return nil
}

// names says whether an account of the list names a secret.
func (l List) names(ref string) bool {
	return slices.ContainsFunc(l.Accounts, func(a Account) bool { return slices.Contains(a.source().SecretRefs(), ref) })
}

func (a Account) source() ManagedSource {
	return ManagedSource{API: a.API, BaseURL: a.BaseURL, Preset: a.Preset, Key: a.Key, Env: a.Env, SecretEnv: a.SecretEnv}
}

// ParseList reads the list. "" is a list nobody wrote yet; a bare array is the one published before the list was
// followed.
func ParseList(raw string) (List, error) {
	raw = strings.TrimSpace(raw)
	out := List{Version: ListVersion}
	if raw == "" {
		return out, nil
	}
	if strings.HasPrefix(raw, "[") {
		var old []Declared
		if json.Unmarshal([]byte(raw), &old) != nil {
			return List{}, ErrListBad
		}
		out.legacy = true
		for _, d := range old {
			a := Account{ID: d.ID, Name: d.Name, API: d.API, BaseURL: d.BaseURL, Preset: d.Preset, Key: d.Key, Env: d.Env, SecretEnv: d.SecretEnv, Default: d.Default}
			for _, id := range d.Models {
				a.Models = append(a.Models, Model{ID: id})
			}
			if d.ID != "" && !d.Remove && out.find(d.ID) == nil {
				out.Accounts = append(out.Accounts, a)
			}
		}
		return out, nil
	}
	var head struct {
		Version int `json:"version"`
	}
	if json.Unmarshal([]byte(raw), &head) != nil || head.Version < ListVersion {
		return List{}, ErrListBad
	}
	if head.Version > ListVersion {
		return List{}, ErrListNewer
	}
	var got List
	if json.Unmarshal([]byte(raw), &got) != nil {
		return List{}, ErrListBad
	}
	out.Removed = got.Removed
	for _, a := range got.Accounts {
		if have := out.find(a.ID); have == nil {
			out.Accounts = append(out.Accounts, a)
		} else if a.UpdatedAt > have.UpdatedAt {
			*have = a
		}
	}
	return out, nil
}

// encode is the list as it is written, without the bare model ids when it would be too big with them.
func (l List) encode() (string, error) {
	l.Version = ListVersion
	if l.Accounts == nil {
		l.Accounts = []Account{}
	}
	raw, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxList {
		l.Accounts = slices.Clone(l.Accounts)
		for i := range l.Accounts {
			l.Accounts[i].Models = slices.DeleteFunc(slices.Clone(l.Accounts[i].Models), plainModel)
		}
		if raw, err = json.Marshal(l); err != nil {
			return "", err
		}
	}
	if len(raw) > MaxList {
		return "", ErrListBig
	}
	return string(raw), nil
}

// plainModel: the provider listed it and the person did nothing to it.
func plainModel(m Model) bool { return !m.Manual && !m.Edited }

// sharedID is the id an account may have in the list.
func validSharedID(id string) bool {
	return declaredID.MatchString(id) && !strings.HasPrefix(id, "env-")
}

// copyID is the id a machine of before gave its copy of an imported account.
func copyID(id string) string {
	sum := sha256.Sum256([]byte(id))
	return fmt.Sprintf("copy-%x", sum[:12])
}

// apartID is the id in the list of an account whose own id is another account's there. It is the same however often
// it is asked, so a sync that was cut short makes no second one.
func apartID(p Provider) string {
	sum := sha256.Sum256([]byte(p.ID + "\x00" + strconv.FormatInt(p.CreatedAt, 10)))
	stem := slug(p.ID)
	if stem == "" {
		stem = "provider"
	}
	return stem + "-" + hex.EncodeToString(sum[:3])
}

// mayHoldSecret finds a credential in a variable that is not one by its name: a header line, an address with a password.
var mayHoldSecret = regexp.MustCompile(`(?i)(bearer|basic)\s+\S|authorization\s*:|api[-_]?key\s*[:=]|://[^/\s]*@`)

// homeHost says whether a host is one of this machine's or of its network, by the name alone: LocalHost would ask the
// DNS, and the answer would change with the network the machine is in.
func homeHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if a, err := netip.ParseAddr(host); err == nil {
		return privateAddr(a) || a.IsUnspecified()
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local")
}

// stays says why an account does not leave its machine, by what the account itself is; "" for one that may travel. The
// secrets it names are looked at by the sync.
func (p Provider) stays() string {
	u, err := url.Parse(p.BaseURL)
	switch {
	case p.Private:
		return StayPrivate
	case err != nil || u.Scheme != "https" || p.Preset == PresetLocal || homeHost(u.Hostname()):
		return StayLocal
	case p.Proxy != "":
		return StayProxy
	}
	for _, v := range p.Env {
		switch {
		case v.Secret && SharedRef(v.Ref):
			return StayVault
		case v.Secret:
		case strings.HasPrefix(v.Value, "/") || strings.HasPrefix(v.Value, "~"):
			return StayPath
		case agents.ClaudeSubscriptionToken(v.Value):
			return ReasonSubscriptionToken
		case mayHoldSecret.MatchString(v.Value) || strings.Contains(strings.ToUpper(v.Name), "HEADER"):
			return StayVariable
		}
	}
	if SharedRef(p.KeyRef) {
		return StayVault
	}
	src := p.declared().ManagedSource
	src.Models = nil
	if _, err := src.Clean(); err != nil {
		return StayVariable
	}
	return ""
}

// account is an account as the list keeps it. The models the person added or changed travel whole; the ones the
// provider lists, by their ids and only while there are few.
func (p Provider) account() Account {
	d := p.declared()
	a := Account{ID: p.SharedID, Name: p.listName(), API: p.API, BaseURL: p.BaseURL, Preset: p.Preset, Key: d.Key, Env: d.Env, SecretEnv: d.SecretEnv,
		Default: p.Default, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	plain := 0
	for _, m := range p.Models {
		if plainModel(m) {
			plain++
		}
	}
	for _, m := range p.Models {
		switch {
		case !plainModel(m):
			m.InPrice, m.OutPrice = 0, 0
			a.Models = append(a.Models, m)
		case plain <= maxPlainModels:
			a.Models = append(a.Models, Model{ID: m.ID})
		}
	}
	return a
}

// listName is the account's name in the list.
func (p Provider) listName() string {
	if p.SharedName != "" {
		return p.SharedName
	}
	return p.Name
}

// arrives checks an entry of the list before it becomes an account here; "" when it may.
func (a Account) arrives() string {
	src, err := a.source().Clean()
	if err != nil || !validSharedID(a.ID) || !strings.HasPrefix(src.BaseURL, "https://") || src.Preset == PresetLocal ||
		slices.ContainsFunc(src.SecretRefs(), SharedRef) {
		return WaitBad
	}
	if _, err := cleanName(a.Name); err != nil {
		return WaitBad
	}
	if _, err := cleanModels(a.Models); err != nil {
		return WaitBad
	}
	return ""
}

// into gives the account have what the list says. have is the account here, or an empty one with an id.
func (a Account) into(have Provider) Provider {
	src, _ := a.source().Clean()
	got := src.provider("", a.Name)
	next := have
	same := sameServer(have.BaseURL, got.BaseURL) && have.API == got.API
	next.SharedID, next.SharedName, next.Name = a.ID, "", a.Name
	next.API, next.BaseURL, next.Preset, next.KeyRef, next.Env = got.API, got.BaseURL, got.Preset, got.KeyRef, got.Env
	if a.CreatedAt != 0 || next.CreatedAt == 0 {
		next.CreatedAt = a.CreatedAt
	}
	next.UpdatedAt = a.UpdatedAt
	models, _ := cleanModels(a.Models)
	var known []Model
	if same {
		known = have.Models
	} else {
		next.ModelsAt = 0
	}
	known = append(slices.Clone(known), presetModels(a.Preset)...)
	plain := false
	for i, m := range models {
		if !plainModel(m) {
			continue
		}
		plain = true
		if k := slices.IndexFunc(known, func(x Model) bool { return x.ID == m.ID && plainModel(x) }); k >= 0 {
			models[i] = known[k]
		}
	}
	if !plain {
		// The provider's own list did not travel: the one known here stays.
		for _, m := range known {
			if plainModel(m) && len(models) < MaxModels && !slices.ContainsFunc(models, func(x Model) bool { return x.ID == m.ID }) {
				models = append(models, m)
			}
		}
	}
	if next.Models = models; models == nil {
		next.Models = []Model{}
	}
	return next
}

// Left is an account that did not travel, with the reason.
type Left struct {
	// ID is the account's id here, or its id in the list for one that is not here yet.
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	// Secret and Site are the secret it waits for and the server it is for.
	Secret string `json:"-"`
	Site   string `json:"-"`
}

// merging is what one merge is made of: the machine's registry, prepared (every account that may travel has its id in
// the list), the list, and what is known of the secrets.
type merging struct {
	have fileBody
	list List
	// out are the accounts of this machine that go into the list if they changed last, by their ids there.
	out map[string]Account
	// still are the ones in the list that stay as they are on both sides: here they are not portable any more.
	still map[string]bool
	// wait are the entries of the list that cannot be used here yet, with the reason.
	wait map[string]string
	// send and take say which way it goes.
	send, take bool
	now        int64
}

type merged struct {
	body    fileBody
	list    List
	waiting []Left
}

// merge joins the two by the ids in the list. A removal at or after the last change wins, then the later change; on a
// tie nothing moves. What one side does not have is no removal.
func (m merging) merge() merged {
	body := m.have
	body.Providers = slices.Clone(m.have.Providers)
	body.Removed = map[string]Removal{}
	old := m.now - removedKeep.Milliseconds()
	for id, r := range m.have.Removed {
		if r.At > old || len(r.Keys) > 0 {
			body.Removed[id] = r
		}
	}
	list := List{Version: ListVersion, Removed: map[string]int64{}}
	gone := map[string]bool{}
	for id, at := range m.list.Removed {
		if at > old {
			list.Removed[id] = at
		}
	}
	at := func(id string) int { // the account here
		return slices.IndexFunc(body.Providers, func(p Provider) bool { return p.SharedID == id })
	}

	// Removals first: they make room.
	ids := map[string]bool{}
	for id := range list.Removed {
		ids[id] = true
	}
	for id := range body.Removed {
		ids[id] = true
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		when := max(list.Removed[id], body.Removed[id].At)
		i, r := at(id), m.list.find(id)
		var last int64 = -1
		if i >= 0 {
			last = body.Providers[i].UpdatedAt
		}
		if r != nil {
			last = max(last, r.UpdatedAt)
		}
		if when < last {
			// Changed after the removal: it stays, and so do its secrets.
			delete(list.Removed, id)
			delete(body.Removed, id)
			continue
		}
		gone[id] = true
		list.Removed[id] = when
		if m.take {
			body.Removed[id] = Removal{At: when, Keys: body.Removed[id].Keys}
			if i >= 0 {
				body.Providers = slices.Delete(body.Providers, i, i+1)
			}
		}
	}

	// The groups that have an account here already: a new one never takes the default from it.
	settled := map[string]bool{}
	for _, p := range body.Providers {
		settled[p.Group()] = true
	}
	mark := func(i int) {
		for j := range body.Providers {
			if body.Providers[j].Group() == body.Providers[i].Group() {
				body.Providers[j].Default = j == i
			}
		}
	}
	var waiting []Left
	entries := slices.Clone(m.list.Accounts)
	slices.SortFunc(entries, func(a, b Account) int { return cmp.Or(cmp.Compare(a.UpdatedAt, b.UpdatedAt), cmp.Compare(a.ID, b.ID)) })
	for _, a := range entries {
		if gone[a.ID] {
			continue
		}
		i := at(a.ID)
		mine, sends := m.out[a.ID]
		if i >= 0 && sends && body.Providers[i].UpdatedAt > a.UpdatedAt {
			list.Accounts = append(list.Accounts, mine)
			continue
		}
		list.Accounts = append(list.Accounts, a)
		if !m.take || m.still[a.ID] || i >= 0 && (body.Providers[i].UpdatedAt >= a.UpdatedAt) {
			continue
		}
		reason := m.wait[a.ID]
		if reason == "" && i < 0 && len(body.Providers) >= MaxProviders {
			reason = ReasonTooMany
		}
		if reason != "" {
			waiting = append(waiting, Left{ID: a.ID, Name: a.Name, Reason: reason})
			continue
		}
		if i >= 0 {
			was := body.Providers[i].Default
			body.Providers[i] = a.into(body.Providers[i])
			if body.Providers[i].Default = was; a.Default {
				mark(i)
			}
			continue
		}
		p := a.into(Provider{ID: freeID(body.Providers, a.ID)})
		body.Providers = append(body.Providers, p)
		if a.Default && !settled[p.Group()] {
			mark(len(body.Providers) - 1)
		}
	}
	for id, a := range m.out {
		if !gone[id] && m.list.find(id) == nil {
			list.Accounts = append(list.Accounts, a)
		}
	}
	slices.SortFunc(list.Accounts, byAge)
	nameAccounts(body.Providers, list.Accounts)
	settleDefaults(body.Providers)
	if len(body.Removed) == 0 {
		body.Removed = nil
	}
	if !m.send {
		list = m.list
	}
	slices.SortFunc(waiting, func(a, b Left) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
	return merged{body: body, list: list, waiting: waiting}
}

func byAge(a, b Account) int {
	return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.ID, b.ID))
}

// freeID is the id here of an account that arrives: the one it has in the list, or, when another account here has
// that, the one a copy of it has always had.
func freeID(list []Provider, id string) string {
	taken := func(id string) bool { return slices.ContainsFunc(list, func(p Provider) bool { return p.ID == id }) }
	if !taken(id) {
		return id
	}
	for id = copyID(id); taken(id); id = copyID(id) {
	}
	return id
}

// nameAccounts tells accounts of one name apart. In the list the later made one takes the next number, so every
// machine comes to the same; an account of this machine alone that has the name moves only the name here.
func nameAccounts(list []Provider, entries []Account) {
	type naming struct{ raw, shown string }
	var shown []Provider
	want := map[string]naming{}
	for _, a := range entries {
		name := numbered(shown, a.Name)
		shown = append(shown, Provider{Name: name})
		want[a.ID] = naming{a.Name, name}
	}
	// follows: the account is called as its entry in the list says. One that is left alone keeps its name here.
	follows := func(p Provider) bool {
		w, ok := want[p.SharedID]
		return ok && p.SharedID != "" && w.raw == p.listName()
	}
	var own []Provider
	for _, p := range list {
		if !follows(p) {
			own = append(own, p)
		}
	}
	for i := range list {
		p := &list[i]
		if !follows(*p) {
			continue
		}
		name := want[p.SharedID].shown
		if slices.ContainsFunc(own, func(x Provider) bool { return sameName(x.Name, name) }) {
			name = numbered(slices.Concat(own, shown), name)
			own = append(own, Provider{Name: name})
		}
		raw := p.listName()
		if p.Name, p.SharedName = name, ""; name != raw {
			p.SharedName = raw
		}
	}
}

// numbered is freeName within the length a name may have.
func numbered(list []Provider, name string) string {
	next := freeName(list, name)
	for r := []rune(name); len([]rune(next)) > MaxName && len(r) > 1; {
		r = r[:len(r)-1]
		next = freeName(list, strings.TrimSpace(string(r)))
	}
	return next
}

// changesBetween are the changes of accounts between two registries, as the hearers of one are told them.
type accountChange struct {
	what          string
	before, after *Provider
}

func changesBetween(was, is []Provider) []accountChange {
	var out []accountChange
	bare := func(p Provider) string {
		p.SharedID, p.SharedName, p.Private, p.CreatedAt, p.UpdatedAt = "", "", false, 0, 0
		raw, _ := json.Marshal(p)
		return string(raw)
	}
	find := func(list []Provider, id string) *Provider {
		for _, p := range list {
			if p.ID == id {
				return &p
			}
		}
		return nil
	}
	for _, p := range was {
		if find(is, p.ID) == nil {
			out = append(out, accountChange{"removed", &p, nil})
		}
	}
	for _, p := range is {
		before := find(was, p.ID)
		switch {
		case before == nil:
			out = append(out, accountChange{"created", nil, &p})
		case bare(*before) != bare(p) || before.UpdatedAt != p.UpdatedAt:
			// The key may have a new value under the name it had: that is a change too.
			out = append(out, accountChange{"updated", before, &p})
		}
	}
	return out
}
