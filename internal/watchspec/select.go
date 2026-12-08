package watchspec

import (
	"slices"
	"strings"
)

// Event is a bus event as a watcher reads it: the JSON of the hub's eventbus.Event (type, source, connection, ext,
// thread, actor, mine, facts, ref, url, at, seq, id), as a map.
type Event = map[string]any

// KeyNames are the named keys of a selector and how each reads an event. A name outside this list reads the fact of
// that name.
var KeyNames = map[string]string{
	"type":       "the event's type",
	"source":     "where it came from: telegram-account, mcp:youtrack, gitlab…",
	"connection": "the person's connection it came through",
	"chat":       "the chat or thread: thread (tg:<chat id> in Telegram)",
	"thread":     "the same as chat",
	"message":    "the message: facts.msg, else ext",
	"reply_to":   "the message this one answers: facts.reply_to",
	"poll":       "the poll: facts.poll_id, else the message of a chat.poll event",
	"task":       "the task or issue: facts.issue, facts.key, else ext",
	"person":     "who did it: actor",
	"actor":      "the same as person",
	"mine":       "true when the person did it themselves",
	"ext":        "the source's own id of the thing",
}

// KeyOf reads a named key of an event.
func KeyOf(e Event, name string) string {
	facts := factsOf(e)
	switch name {
	case "type", "source", "connection", "ext", "actor":
		return Str(e[name])
	case "chat", "thread":
		return Str(e["thread"])
	case "message":
		if v := facts["msg"]; v != "" {
			return v
		}
		return Str(e["ext"])
	case "reply_to":
		return facts["reply_to"]
	case "poll":
		if v := facts["poll_id"]; v != "" {
			return v
		}
		if strings.HasSuffix(Str(e["type"]), ".poll") {
			if v := facts["msg"]; v != "" {
				return v
			}
			return Str(e["ext"])
		}
		return ""
	case "task":
		for _, k := range []string{"issue", "key", "task"} {
			if v := facts[k]; v != "" {
				return v
			}
		}
		return Str(e["ext"])
	case "person":
		return Str(e["actor"])
	case "mine":
		if Truthy(e["mine"]) {
			return "true"
		}
		return "false"
	}
	return facts[name]
}

func factsOf(e Event) map[string]string {
	out := map[string]string{}
	switch f := e["facts"].(type) {
	case map[string]any:
		for k, v := range f {
			out[k] = Str(v)
		}
	case map[string]string:
		return f
	}
	return out
}

// Match says whether a selector takes an event. where is the parsed Where (nil for none).
func (s Select) Match(e Event, where *Expr, env map[string]any) bool {
	if len(s.Types) > 0 && !slices.ContainsFunc(s.Types, func(t string) bool { return typeMatches(t, Str(e["type"])) }) {
		return false
	}
	if !oneOf(s.Sources, Str(e["source"]), false) || !oneOf(s.Connections, Str(e["connection"]), false) ||
		!oneOf(s.Exts, Str(e["ext"]), false) {
		return false
	}
	if len(s.Threads) > 0 && !slices.ContainsFunc(s.Threads, func(t string) bool { return globMatch(t, Str(e["thread"])) }) {
		return false
	}
	if !oneOf(s.Actors, Str(e["actor"]), true) {
		return false
	}
	if s.Mine != nil && *s.Mine != Truthy(e["mine"]) {
		return false
	}
	facts := factsOf(e)
	for k, want := range s.Facts {
		if !valueMatches(want, facts[k]) {
			return false
		}
	}
	for k, want := range s.Keys {
		if !valueMatches(want, KeyOf(e, k)) {
			return false
		}
	}
	if where != nil {
		ok, err := where.Bool(env)
		if err != nil || !ok {
			return false
		}
	}
	return true
}

func oneOf(list []string, v string, fold bool) bool {
	if len(list) == 0 {
		return true
	}
	for _, x := range list {
		if x == v || (fold && strings.EqualFold(x, v)) {
			return true
		}
	}
	return false
}

// valueMatches: "*" is any non-empty value, "a|b" is either, "x*" is a prefix; else equal.
func valueMatches(want, got string) bool {
	if want == "*" {
		return got != ""
	}
	for _, alt := range strings.Split(want, "|") {
		if globMatch(alt, got) {
			return true
		}
	}
	return false
}

func globMatch(pattern, v string) bool {
	if p, ok := strings.CutSuffix(pattern, "*"); ok {
		return strings.HasPrefix(v, p)
	}
	return pattern == v
}

func typeMatches(pattern, typ string) bool {
	if domain, ok := strings.CutSuffix(pattern, ".*"); ok {
		return strings.HasPrefix(typ, domain+".")
	}
	return pattern == typ
}

// BusFilter is the part of a selector the bus's own filter can say (types, sources, connections, facts, mine), for a
// subscription that reads less than every event.
func (s Select) BusFilter() (types, sources, connections []string, facts map[string]string, mine *bool) {
	facts = map[string]string{}
	for k, v := range s.Facts {
		if v != "*" && !strings.ContainsAny(v, "|*") {
			facts[k] = v
		}
	}
	return s.Types, s.Sources, s.Connections, facts, s.Mine
}
