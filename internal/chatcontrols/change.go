package chatcontrols

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// Scope retries to this chat and this user turn, even when two accounts
// offer the same model. The MCP client cannot choose a v2 operation id.
func operation(c wire.Conversation, args *jsvalue.Object) string {
	values := map[string]any{}
	for _, k := range args.Keys() {
		values[k], _ = args.Get(k)
	}
	raw, _ := json.Marshal([]any{c.ID, c.CreatedAt, c.LastPromptAt, values})
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("current-chat-%x", sum[:16])
}

func (t Tools) stillCurrent(c wire.Conversation) bool {
	next, ok := t.current()
	return ok && c.CreatedAt == next.CreatedAt && c.Session == next.Session && c.Person == next.Person &&
		c.LastPromptAt == next.LastPromptAt && c.Provider == next.Provider && c.RunsIn == next.RunsIn &&
		reflect.DeepEqual(c.Model, next.Model) && reflect.DeepEqual(c.PendingModel, next.PendingModel)
}

func (t Tools) change(ctx context.Context, c wire.Conversation, args *jsvalue.Object) *jsvalue.Object {
	if asked, _ := args.Get("user_requested"); asked != true {
		return refused("a direct user request for this chat is required")
	}
	if raw, ok := args.Get("title"); ok {
		title, valid := raw.(string)
		if !valid || args.Len() != 2 || !validTitle(title) {
			return refused("use a non-empty single-line title of at most 200 characters, without model options")
		}
		title = strings.TrimSpace(title)
		cmd := wire.ConversationRenameCmd{OpID: operation(c, args), ID: c.ID, Title: title}
		if !t.stillCurrent(c) || ctx.Err() != nil {
			return refused("chat changed, read current_chat_settings")
		}
		res := t.Runtime.Do(ctx, "", cmd)
		if res.R != wire.ResultAccepted {
			return refused("rename not confirmed: " + string(res.Code))
		}
		after, ok := t.current()
		if !ok || after.CreatedAt != c.CreatedAt || after.Person != c.Person || after.Title != title || after.TitleSource != wire.TitleFromUser {
			return result(map[string]string{"status": "accepted_unconfirmed"})
		}
		return result(map[string]string{"status": "applied", "title": after.Title})
	}
	if t.Switch == nil {
		return refused("turn-boundary model changes unavailable")
	}
	if c.PendingModel != nil {
		return refused("another change is pending, read current_chat_settings")
	}
	var current wire.Model
	if c.Model != nil {
		current = *c.Model
	}
	p, profile := c.Provider, current.Profile
	cmd := wire.ModelCmd{ID: c.ID, Model: current.ID}
	for _, k := range args.Keys() {
		value, _ := args.Get(k)
		switch k {
		case "user_requested":
		case "provider", "profile", "agent_model", "effort":
			s, ok := value.(string)
			if !ok || (s == "" && k != "profile") || strings.TrimSpace(s) != s {
				return refused("expected an exact catalog value")
			}
			switch k {
			case "provider":
				p = wire.Provider(s)
			case "profile":
				profile = s
			case "agent_model":
				cmd.Model = s
			case "effort":
				e := wire.Effort(s)
				cmd.Effort = &e
			}
		case "fast", "ultracode":
			b, ok := value.(bool)
			if !ok {
				return refused("mode must be a boolean")
			}
			if k == "fast" {
				cmd.Fast = &b
			} else {
				cmd.Ultracode = &b
			}
		default:
			return refused("unknown argument, target and permissions are not configurable")
		}
	}
	if !knownProvider(p) || (p != c.Provider && !args.Has("profile")) {
		return refused("select an exact provider and profile, empty profile for its own account")
	}
	same := p == c.Provider && profile == current.Profile
	if !same && !args.Has("agent_model") {
		return refused("an account change requires an explicit agent_model")
	}
	if !args.Has("agent_model") && cmd.Effort == nil && cmd.Fast == nil && cmd.Ultracode == nil {
		return refused("no change requested")
	}
	list, err := t.accounts(ctx, p)
	if err != nil {
		return refused(err.Error())
	}
	target, err := resolve(list, p, profile, cmd.Model, c)
	if err != nil {
		return refused(err.Error())
	}
	if cmd.Effort != nil && !slices.Contains(target.Efforts, *cmd.Effort) {
		return refused("unsupported effort for this model")
	}
	var base *wire.Model
	if same {
		base = c.Model
	}
	if cmd.FastAfter(base) && !target.Fast || cmd.UltracodeAfter(base) && !target.Ultra {
		return refused("unsupported mode for this model")
	}
	cmd.OpID = operation(c, args)
	if cmd.Validate() != nil || ctx.Err() != nil || !t.stillCurrent(c) {
		return refused("chat changed, read current_chat_settings")
	}
	// Never send Permission, a new prompt, an interrupt, or a handoff. The
	// actor alone owns the safe boundary and the eventual outcome.
	res := t.Switch(ctx, c, p, profile, cmd)
	if res.R != wire.ResultAccepted && res.R != wire.ResultQueued {
		return refused("model change not accepted: " + string(res.Code))
	}
	status := "queued"
	if after, ok := t.current(); ok && after.CreatedAt == c.CreatedAt && after.Person == c.Person && after.PendingModel == nil {
		m := after.Model
		if m != nil && after.Provider == p && m.Profile == profile && m.ID == cmd.Model &&
			(cmd.Effort == nil || m.Effort != nil && *cmd.Effort == *m.Effort) &&
			m.Fast == cmd.FastAfter(base) && m.Ultracode == cmd.UltracodeAfter(base) {
			status = "applied"
		}
	}
	return result(map[string]any{"status": status, "requested_provider": p, "requested_profile": profile, "requested_model": cmd.Model, "requested_effort": cmd.Effort})
}

func validTitle(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 200 &&
		strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp, unicode.Bidi_Control)
		}) < 0
}

func (t Tools) pin(ctx context.Context, c wire.Conversation, args *jsvalue.Object) *jsvalue.Object {
	asked, _ := args.Get("user_requested")
	raw, _ := args.Get("pinned")
	pinned, ok := raw.(bool)
	if asked != true || !ok || args.Len() != 2 {
		return refused("an explicit request and a boolean pinned value are required")
	}
	if !t.stillCurrent(c) || ctx.Err() != nil {
		return refused("chat changed, read current_chat_settings")
	}
	if pinned != c.Pinned {
		res := t.Runtime.Do(ctx, "", wire.ConversationPinCmd{OpID: operation(c, args), ID: c.ID, Pinned: pinned})
		if res.R != wire.ResultAccepted {
			return refused("pin not confirmed: " + string(res.Code))
		}
	}
	after, ok := t.current()
	if !ok || after.CreatedAt != c.CreatedAt || after.Person != c.Person || after.Pinned != pinned {
		return result(map[string]string{"status": "accepted_unconfirmed"})
	}
	return result(map[string]any{"status": "applied", "pinned": after.Pinned})
}
