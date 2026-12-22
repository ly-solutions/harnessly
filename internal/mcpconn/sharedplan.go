package mcpconn

import (
	"cmp"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agents"
)

// What goes into the person's record of MCP services, what stays, and the merge of this machine's list with the record.
// shared.go reads and writes, here it is decided.

// Why a service stays on this machine, or one of the record does not come to it or does not work here.
const (
	// StayPrivate: it was here before the machine became this person's.
	StayPrivate = "private"
	// StayAgent: it was found in an agent's own config on this machine.
	StayAgent = "agent-config"
	// StayProgram: it is a command of this machine.
	StayProgram = "program"
	// StayAddress: its address, or one of its settings, is this machine; StayFile: a setting is a file of this machine.
	StayAddress = "local-address"
	StayFile    = "local-file"
	// StayClaude: it signs in with a sign-in of Claude, which never leaves its machine.
	StayClaude = "claude"
	// StaySignIn: nobody has signed in to it here yet, or the sign-in ran out.
	StaySignIn = "not-signed-in"
	// StayClash: this machine and the person's others each connected the same service on their own.
	StayClash = "clash"
	// StayHeld: its credentials cannot be read here or are not taken by the safe.
	StayHeld = "held"
	// StayTwo: this machine has other credentials or another address for it than the person's others, and they have not
	// chosen yet (apart.go).
	StayTwo = "two-values"
	// StayNamed: a key of it is a secret of the safe that is another one on the person's other machines (Left.Secret).
	StayNamed = "named-secret"
	// StayNoSecret: the record names it, and its credentials are not in the safe.
	StayNoSecret = "no-secret"
	// StayNoProgram: it came, and the program it needs is not on this machine.
	StayNoProgram = "no-program"
	// StayNewer: it is of a catalog later than this machine's.
	StayNewer = "newer"
)

// Left is a service that did not travel, or that does not work where it came.
type Left struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
	// Machine is the name of the person's other machine it stays on; "" when it is about this one.
	Machine string `json:"machine,omitempty"`
	// Program is the command that is missing (StayNoProgram).
	Program string `json:"program,omitempty"`
	// Secret is the name of the secret that is not the same everywhere (StayNamed).
	Secret    string `json:"secret,omitempty"`
	CatalogID string `json:"catalogId,omitempty"`
}

const (
	// notesFresh is how often a machine says again what stays on it, notesKeep how long that is believed: a machine that
	// is gone is not told of forever.
	notesFresh = 7 * 24 * time.Hour
	notesKeep  = 30 * 24 * time.Hour
	notesMax   = 50
)

// machineNote is what one machine of the person keeps to itself.
type machineNote struct {
	Name  string    `json:"name,omitempty"`
	At    time.Time `json:"at"`
	Stays []Left    `json:"stays"`
}

type sharedRecord struct {
	Version int                  `json:"version"`
	Servers []Server             `json:"servers"`
	Removed map[string]time.Time `json:"removed,omitempty"`
	// Machines are by a random id of each machine's own.
	Machines map[string]machineNote `json:"machines,omitempty"`
}

// changed is when the person last changed the service.
func (srv Server) changed() time.Time {
	if !srv.UpdatedAt.IsZero() {
		return srv.UpdatedAt
	}
	return srv.CreatedAt
}

// after is the time of a change that follows one made at before: a clock that is behind does not lose it.
func after(now, before time.Time) time.Time {
	if now.After(before) {
		return now
	}
	return before.Add(time.Millisecond)
}

// portable is the server as the record has it: without what each machine finds out for itself, and without what its
// catalog says. A command never comes out of the record.
func portable(srv Server) Server {
	srv.State, srv.Problem, srv.Tools, srv.CheckedAt, srv.Agent, srv.UpdatedAt = "", "", nil, time.Time{}, nil, srv.changed()
	srv.Aliases = slices.Clone(srv.Aliases)
	if srv.Custom != nil {
		return srv
	}
	if _, ok := catalogEntry(srv.CatalogID); !ok {
		return srv
	}
	srv.Command, srv.FixedEnv, srv.Env, srv.APIHeaders, srv.APIQuery, srv.CheckPath, srv.Guide = nil, nil, nil, nil, nil, "", ""
	if srv.Transport == Stdio || srv.Transport == API {
		srv.URL = ""
	}
	return srv
}

// sameService says whether the person would see no difference between the two.
func sameService(a, b Server) bool {
	a, b = portable(a), portable(b)
	a.UpdatedAt, b.UpdatedAt = time.Time{}, time.Time{}
	return sameJSON(a, b)
}

func sameJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(x) == string(y)
}

// settled fills a server of the record with what this machine's catalog says; the reason when it cannot be here.
func (srv Server) settledHere() (Server, string) {
	entry, known := catalogEntry(srv.CatalogID)
	switch {
	case srv.Custom != nil:
		if srv.Transport == Stdio || len(srv.Command) > 0 {
			return srv, StayProgram
		}
	case !known && srv.CatalogID != "":
		return srv, StayNewer
	case known && entry.Transport != srv.Transport && (entry.Transport == Stdio || srv.Transport == Stdio || entry.Transport == API || srv.Transport == API):
		return srv, StayNewer
	case known && srv.Transport == Stdio:
		srv.URL = "stdio:" + entry.ID
	case known && srv.Transport == API:
		srv.URL = entry.URL
	case !known && srv.Transport != HTTP && srv.Transport != SSE:
		return srv, StayNewer
	}
	if known && srv.Custom == nil {
		srv.Command, srv.FixedEnv, srv.Env = slices.Clone(entry.Command), entry.FixedEnv, slices.Clone(entry.Env)
		srv.APIHeaders, srv.APIQuery, srv.CheckPath, srv.Guide = entry.APIHeaders, entry.APIQuery, entry.CheckPath, entry.Guide
	}
	if srv.Transport != Stdio && loopback(srv.URL) {
		return srv, StayAddress
	}
	return srv, ""
}

// holdsClaude says whether a sign-in of Claude is part of what the record says of a server: an address may carry one.
func holdsClaude(srv Server) bool {
	raw, err := json.Marshal(portable(srv))
	return err != nil || agents.HoldsClaudeSubscriptionToken(string(raw))
}

// stays is why a server of this machine is not for the person's others, as far as the server itself tells it.
func stays(srv Server) string {
	_, known := catalogEntry(srv.CatalogID)
	switch {
	case srv.Agent != nil && !srv.Agent.Adopted:
		return StayAgent
	case srv.Transport == Stdio && (srv.Custom != nil || !known || srv.Auth == AuthNone):
		return StayProgram
	case srv.Transport != Stdio && here(srv.URL):
		return StayAddress
	case srv.Auth == AuthOAuth && claudeHost(srv.URL), holdsClaude(srv):
		return StayClaude
	case srv.State == StateSignIn:
		return StaySignIn
	}
	return ""
}

// credStays is the same as its credentials tell it.
func credStays(srv Server, c cred) string {
	if c.claude() {
		return StayClaude
	}
	for _, v := range c.Env {
		if here(v) {
			return StayAddress
		}
		if srv.Transport == Stdio && (strings.HasPrefix(v, "~/") || strings.HasPrefix(v, "/") || strings.HasPrefix(v, "file:")) {
			return StayFile
		}
	}
	switch srv.Auth {
	case AuthOAuth:
		if c.OAuth == nil || c.OAuth.AccessToken == "" {
			return StaySignIn
		}
	case AuthHeader:
		if c.Header == "" {
			return StaySignIn
		}
	}
	return ""
}

// boundHere is why a server with these credentials cannot be on several machines whatever its state is; "" when it can.
func boundHere(srv Server, c cred) string {
	why := stays(srv)
	if why == "" || why == StaySignIn {
		why = credStays(srv, c)
	}
	switch why {
	case StayClaude, StayAddress, StayFile, StayProgram:
		return why
	}
	return ""
}

// here says whether a value names this machine: an address of the loopback, with a scheme or without one.
func here(v string) bool {
	v = strings.TrimSpace(v)
	if strings.Contains(v, "://") {
		return loopback(v)
	}
	host := v
	if h, _, err := net.SplitHostPort(v); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return strings.EqualFold(host, "localhost") || ip != nil && ip.IsLoopback()
}

func claudeHost(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return slices.ContainsFunc([]string{"claude.ai", "claude.com", "anthropic.com"}, func(d string) bool {
		return host == d || strings.HasSuffix(host, "."+d)
	})
}

// claude says whether a sign-in of a Claude subscription is among the credentials, by itself or as a part of a value.
func (c cred) claude() bool {
	values := append(slices.Collect(maps.Values(c.Env)), c.Header)
	values = append(values, strings.Fields(c.Header)...)
	if c.OAuth != nil {
		if claudeHost(c.OAuth.TokenEndpoint) {
			return true
		}
		values = append(values, c.OAuth.AccessToken, c.OAuth.RefreshToken)
	}
	return slices.ContainsFunc(values, func(v string) bool {
		return agents.ClaudeSubscriptionToken(v) || agents.HoldsClaudeSubscriptionToken(v)
	})
}

// rivals says whether two servers are one service that two machines connected on their own. Which of them the person
// means is theirs to say.
func rivals(a, b Server) bool {
	if a.ID == b.ID || a.Owner != b.Owner || a.SeparateAccount || b.SeparateAccount {
		return false
	}
	if a.Owner != "" || a.CatalogID != "" && a.CatalogID == b.CatalogID {
		return true
	}
	key := normOfServer(a)
	return key != "" && key == normOfServer(b)
}

func serverByID(list []Server, id string) (Server, bool) {
	i := slices.IndexFunc(list, func(x Server) bool { return x.ID == id })
	if i < 0 {
		return Server{}, false
	}
	return list[i], true
}

func serverIDs(list []Server) []string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		out = append(out, x.ID)
	}
	return out
}

func leftOf(srv Server, reason string) Left {
	return Left{ID: srv.ID, Name: srv.Name, Reason: reason, CatalogID: srv.CatalogID}
}

// merged is what a round makes of the two lists.
type mergedLists struct {
	list    []Server // this machine's
	record  []Server
	removed map[string]time.Time
	made    []string // of this machine, new to the record
	taken   []string // came from the record now
	check   []string // came or signed in anew elsewhere: to be tried here
	left    []string // removed elsewhere
	here    []Left
	waiting []Left
}

func removals(now time.Time, all ...map[string]time.Time) map[string]time.Time {
	var out map[string]time.Time
	for _, m := range all {
		for id, at := range m {
			if now.Sub(at) < removedKeep && at.After(out[id]) {
				if out == nil {
					out = map[string]time.Time{}
				}
				out[id] = at
			}
		}
	}
	return out
}

// mergeShared merges mine with the record: of two versions of a server the later one, a removal over every change made
// before it. stay names the servers of this machine that do not go into the record and why.
func mergeShared(mine []Server, mineRemoved map[string]time.Time, stay map[string]string, rec sharedRecord, now time.Time) mergedLists {
	out := mergedLists{removed: removals(now, mineRemoved, rec.Removed)}
	gone := func(x Server) bool {
		at, ok := out.removed[x.ID]
		return ok && !x.changed().After(at)
	}
	for _, r := range rec.Servers {
		if x, ok := serverByID(mine, r.ID); ok && stay[x.ID] == "" && x.changed().After(r.changed()) {
			r = portable(x)
		}
		if !gone(r) {
			out.record = append(out.record, r)
		}
	}
	made := slices.DeleteFunc(slices.Clone(mine), func(x Server) bool {
		_, known := serverByID(rec.Servers, x.ID)
		return known || gone(x) || stay[x.ID] != ""
	})
	slices.SortStableFunc(made, func(a, b Server) int { return cmp.Or(a.CreatedAt.Compare(b.CreatedAt), cmp.Compare(a.ID, b.ID)) })
	held := map[string]string{}
	for _, x := range made {
		if slices.ContainsFunc(out.record, func(r Server) bool { return rivals(r, x) }) {
			held[x.ID] = StayClash
			continue
		}
		out.record = append(out.record, portable(x))
		out.made = append(out.made, x.ID)
	}

	for _, x := range mine {
		why := cmp.Or(stay[x.ID], held[x.ID])
		if gone(x) && why != StayPrivate && why != StayTwo {
			out.left = append(out.left, x.ID)
			continue
		}
		if r, ok := serverByID(out.record, x.ID); ok && why == "" && r.changed().After(x.changed()) {
			next, bad := r.settledHere()
			if bad != "" {
				out.waiting = append(out.waiting, leftOf(r, bad))
			} else {
				next.Agent = x.Agent
				if next.Slug == "" {
					next.Slug = x.Slug
				}
				next.Slug = uniqueSlug(next.Slug, mine, x.ID)
				next.State, next.Problem, next.Tools, next.CheckedAt = x.State, x.Problem, x.Tools, x.CheckedAt
				if next.AuthRevision != x.AuthRevision || next.URL != x.URL || next.Auth != x.Auth || next.HeaderName != x.HeaderName {
					next.State, next.Problem, next.CheckedAt = StateUnreachable, "", time.Time{}
					out.check = append(out.check, x.ID)
				}
				x = next
			}
		}
		if why != "" {
			out.here = append(out.here, leftOf(x, why))
		}
		out.list = append(out.list, x)
	}
	for _, r := range out.record {
		if _, ok := serverByID(mine, r.ID); ok {
			continue
		}
		// One of an agent's config is no rival: the agents' sync makes one of the two (mergeDuplicates).
		if slices.ContainsFunc(out.list, func(x Server) bool { return rivals(x, r) && (x.Agent == nil || x.Agent.Adopted) }) {
			out.waiting = append(out.waiting, leftOf(r, StayClash))
			continue
		}
		next, bad := r.settledHere()
		if bad != "" {
			out.waiting = append(out.waiting, leftOf(r, bad))
			continue
		}
		base := next.Slug
		if base == "" {
			base = slugBase(next)
		}
		next.Slug = uniqueSlug(base, out.list, next.ID)
		next.State = StateUnreachable
		out.list = append(out.list, next)
		out.taken = append(out.taken, r.ID)
		out.check = append(out.check, r.ID)
	}
	return out
}

// noProgram is the command a server needs and this machine lacks. uv is put here by the server's first start.
func noProgram(srv Server) string {
	if srv.Transport != Stdio || len(srv.Command) == 0 {
		return ""
	}
	name := srv.Command[0]
	if name == "uv" || name == "uvx" || strings.ContainsAny(name, `/\`) {
		return ""
	}
	if _, err := exec.LookPath(name); err == nil {
		return ""
	}
	if _, ok := findInstalled(name); ok {
		return ""
	}
	return name
}

// elsewhere is what the person's other machines keep to themselves, without what this machine has of its own.
func elsewhere(rec sharedRecord, me string, list []Server, now time.Time) []Left {
	var out []Left
	for _, id := range slices.Sorted(maps.Keys(rec.Machines)) {
		note := rec.Machines[id]
		if id == me || now.Sub(note.At) > notesKeep {
			continue
		}
		for _, l := range note.Stays {
			if slices.ContainsFunc(list, func(x Server) bool { return x.ID == l.ID || l.CatalogID != "" && x.CatalogID == l.CatalogID }) {
				continue
			}
			l.Machine = cmp.Or(note.Name, "?")
			out = append(out, l)
		}
	}
	return out
}

// notes are the record's with this machine's: written anew when something changed, and once in a while to say that the
// machine is still there.
func notes(rec sharedRecord, me, name string, here []Left, now time.Time) map[string]machineNote {
	out := map[string]machineNote{}
	for id, n := range rec.Machines {
		if now.Sub(n.At) <= notesKeep {
			out[id] = n
		}
	}
	mine := machineNote{Name: name, At: now, Stays: []Left{}}
	for _, l := range here {
		// What a previous owner left here is not told of anywhere.
		if l.Reason != StayPrivate && len(mine.Stays) < notesMax {
			mine.Stays = append(mine.Stays, l)
		}
	}
	if was, ok := out[me]; ok && was.Name == mine.Name && sameJSON(was.Stays, mine.Stays) && now.Sub(was.At) < notesFresh {
		mine.At = was.At
	}
	if _, told := out[me]; !told && len(mine.Stays) == 0 {
		return orNil(out)
	}
	out[me] = mine
	return out
}

func orNil[K comparable, V any](m map[K]V) map[K]V {
	if len(m) == 0 {
		return nil
	}
	return m
}
