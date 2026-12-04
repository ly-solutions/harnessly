package mcpconn

// trigger_add: an agent makes a trigger of a connection's read-only tool — a poll recipe of the connector
// mcp-recipe — like connection_add: the recipe is validated first, then the person says yes on a card
// in the chat, and only then the trigger exists. Every new thing the tool lists is then an event of the journal and
// the digest, in the mode the recipe asks for its first time (the person changes it on /events → Triggers).

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// TriggerPlan is what trigger_add would make: the card's lines, what the dry run found, and the way to make it.
type TriggerPlan struct {
	Name  string
	Pairs []Pair
	// Found is the dry run in a few lines: the newest things as they will be events.
	Found string
	Save  func(ctx context.Context) (string, error)
}

// TriggerPlanner checks a recipe for a connection (an exact account reference or a legacy slug) and runs it once; unmarked allows a tool the server does
// not mark read-only. The runtime gives it: the recipe connector lives beside the hub, not in it.
// replace names an existing trigger (its connection id) whose recipe becomes a new version.
type TriggerPlanner func(ctx context.Context, connection string, recipe json.RawMessage, unmarked bool, name, replace string) (TriggerPlan, error)

// TriggerDrafter maps a candidate's answer to an editable recipe and sample events.
type TriggerDrafter func(context.Context, string, Candidate, map[string]any, bool) (any, error)

// RecipeAccountPrefix distinguishes immutable local account references from legacy recipe slugs.
// Older runtimes cannot resolve the prefix as a slug, so they stop rather than polling the wrong account.
const RecipeAccountPrefix = "account:mcp:"

// WebhookPlanner plans a ready trigger that is a connection of the incoming webhook connector: values are its fields.
type WebhookPlanner func(ctx context.Context, connection, name string, values map[string]string, p TriggerPreset) (TriggerPlan, error)

var triggerAddTool = map[string]any{"name": "trigger_add",
	"description": "Make a trigger of a connection. When the person asks to be told of something («сообщай, когда…»), first look at the connection's ready triggers (candidates true lists them first) and turn one on with preset + params: no recipe to write. Otherwise: its read-only tool that lists things (messages, jobs, records) is polled by a recipe, and every new thing becomes an event of the person's journal and digest — or a notice, or a task for the agent. candidates true (with connection) lists the tools that can be a trigger, with reasons, and the arguments to fill. Use draft with the candidate tool and its arguments to get a recipe and samples. The recipe is checked with two polls first; then the person confirms on a card in this chat, and only then the trigger exists. dry_run only runs it and shows the newest things as they will be events. Never a tool that creates, sends or spends.",
	"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
		"connection":     map[string]any{"type": "string", "description": "the exact connection reference returned by connections (legacy servers may list a slug)"},
		"candidates":     map[string]any{"type": "boolean", "description": "list the best five polling tools (for a gateway, reads its tool catalog)"},
		"draft":          map[string]any{"type": "boolean", "description": "sample the selected candidate and infer its recipe"},
		"tool":           map[string]any{"type": "string", "description": "candidate tool for draft"},
		"gateway_server": map[string]any{"type": "string", "description": "candidate gateway server when tool names are ambiguous"},
		"arguments":      map[string]any{"type": "object", "description": "candidate tool arguments for draft"},
		"recipe": map[string]any{"type": "object", "description": "{trigger: \"message.new\", tool, args: {… \"{{cursor}}\" (or \"{{cursor:number}}\" for a number) where it takes since/after …}, items: dotted path to the list (an object of id → thing works too), id, at, title, actor, url, thread: dotted paths of a thing's fields, cursor: the time or id field, every: \"10m\", filter: {path: text it must contain}, comparisons: [{path, op: =|>|changed_to, value}], metric: {path, above, resetBelow, cooldown, baselinePath} for one number per poll (id: id; optionally multiply the thresholds by baselinePath), strategy: cursor|greatest-id|last-id|unique-ids|snapshot-diff, ignore: [volatile paths for snapshot-diff], mode: digest|notify|agent, via: the gateway object a candidate gives, watch: [fields whose change on a thing seen is an event item.changed «was → now», e.g. status], facts: [up to 8 fields put into the event's facts for rules], next: {path: the next page's cursor in the answer, arg: the argument it goes in} (at most 5 pages a poll), path + query: an API connection's GET instead of a tool (\"{{cursor}}\" in them), script: a JS function (answer, memo) => ({items, memo}) that reshapes each answer in a sandbox with no network, files or timers (200 ms)}",
			"required": []string{"trigger"}},
		"preset":   map[string]any{"type": "string", "description": "a ready trigger's id, as candidates lists them: its recipe (or webhook) is written already"},
		"params":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "the ready trigger's fields, e.g. {\"project\": \"HRN\"}"},
		"replace":  map[string]any{"type": "string", "description": "an existing trigger's connection id: the recipe becomes its new version (the person confirms it, a changed script above all)"},
		"name":     map[string]any{"type": "string", "description": "the person's name for the trigger"},
		"unmarked": map[string]any{"type": "boolean", "description": "the tool is not marked read-only but the person explicitly confirmed it only reads"},
		"why":      map[string]any{"type": "string", "description": "one line for the card: what the person asked for"},
		"dry_run":  map[string]any{"type": "boolean", "description": "verify the recipe with two polls and show samples without saving"},
		"proposal": map[string]any{"type": "string", "description": "the id a call that said \"waiting\" gave: keep waiting for the person's yes"}}}}

func (h *Hub) triggerAdd(ctx context.Context, raw json.RawMessage) map[string]any {
	if h.Triggers == nil || h.Confirm == nil {
		return textResult("trigger_add is not available here", true)
	}
	var a struct {
		Connection    string            `json:"connection"`
		Draft         bool              `json:"draft"`
		Tool          string            `json:"tool"`
		GatewayServer string            `json:"gateway_server"`
		Arguments     map[string]any    `json:"arguments"`
		Candidates    bool              `json:"candidates"`
		Recipe        json.RawMessage   `json:"recipe"`
		Name          string            `json:"name"`
		Unmarked      bool              `json:"unmarked"`
		Why           string            `json:"why"`
		DryRun        bool              `json:"dry_run"`
		Proposal      string            `json:"proposal"`
		Replace       string            `json:"replace"`
		Preset        string            `json:"preset"`
		Params        map[string]string `json:"params"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return textResult("the arguments are not what trigger_add takes: "+err.Error(), true)
	}
	if a.Proposal != "" {
		ans, err := h.Confirm(ctx, ConfirmRequest{ProposalID: a.Proposal}, h.confirmWait())
		if err != nil {
			return textResult("that request is gone (answered, or out of time): call trigger_add again", true)
		}
		return h.answeredAs("trigger_add", ans)
	}
	var srv Server
	var ref string
	candidates := h.S.Candidates
	if h.StrictAccounts {
		local, remote, err := h.resolveToolAccount(ctx, a.Connection)
		if err != nil {
			return textResult(err.Error(), true)
		}
		if remote.ID != "" {
			return textResult(remoteSlug(remote)+": trigger_add cannot attach a recipe to a managed account yet", true)
		}
		srv, ref = local, RecipeAccountPrefix+local.ID
		candidates = h.S.CandidatesExact
	} else {
		var ok bool
		srv, ok = h.serverBySlug(a.Connection)
		if !ok {
			return textResult(fmt.Sprintf("no connection %q: connections lists them", a.Connection), true)
		}
		ref = srv.Slug
	}
	if a.Candidates {
		ready := presetsText(PresetsFor(srv, serverToolNames(srv)))
		cands, err := candidates(ctx, srv.ID)
		if err != nil {
			if ready != "" {
				return textResult(ready+"(could not read its tools for more: "+Reason(err)+")\n", false)
			}
			return textResult("could not read its tools: "+Reason(err), true)
		}
		return textResult(ready+candidatesText(cands), false)
	}
	if a.Draft {
		if h.TriggerDraft == nil {
			return textResult("draft is unavailable here", true)
		}
		cands, err := candidates(ctx, srv.ID)
		if err != nil {
			return textResult("could not read its tools: "+Reason(err), true)
		}
		matches := slices.DeleteFunc(cands, func(c Candidate) bool {
			return !c.Fits || c.Tool != a.Tool || a.GatewayServer != "" && (c.Gateway == nil || c.Gateway.Server != a.GatewayServer)
		})
		if len(matches) != 1 {
			return textResult("select one eligible tool from candidates and specify gateway_server if needed", true)
		}
		result, err := h.TriggerDraft(ctx, ref, matches[0], a.Arguments, a.Unmarked)
		if err != nil {
			return textResult(err.Error(), true)
		}
		encoded, err := json.Marshal(result)
		if err != nil {
			return textResult("could not encode the draft", true)
		}
		return textResult(string(encoded), false)
	}

	var plan TriggerPlan
	var err error
	switch {
	case a.Preset != "":
		plan, err = h.presetPlan(ctx, srv, ref, a.Preset, a.Params, a.Name, a.Replace)
	case len(a.Recipe) == 0:
		if ps := PresetsFor(srv, serverToolNames(srv)); len(ps) > 0 {
			return textResult("give preset (or recipe).\n"+presetsText(ps), true)
		}
		return textResult("give recipe (trigger_add candidates true lists the tools that fit)", true)
	default:
		plan, err = h.Triggers(ctx, ref, a.Recipe, a.Unmarked, a.Name, a.Replace)
	}
	if err != nil {
		return textResult("the recipe does not run: "+err.Error(), true)
	}
	if a.DryRun {
		return textResult("Would make (nothing was made):\n"+pairsText(plan.Pairs)+plan.Found, false)
	}
	title, titleRu := "Make a trigger", "Сделать триггер"
	if a.Replace != "" {
		title, titleRu = "A new version of a trigger", "Новая версия триггера"
	}
	req := ConfirmRequest{Title: title, TitleRu: titleRu, Name: plan.Name, Pairs: plan.Pairs, Why: a.Why, Run: plan.Save}
	ans, err := h.Confirm(ctx, req, h.confirmWait())
	if err != nil {
		return textResult("could not ask the person: "+err.Error(), true)
	}
	return h.answeredAs("trigger_add", ans)
}

func (h *Hub) serverBySlug(slug string) (Server, bool) {
	list, err := h.S.List()
	if err != nil {
		return Server{}, false
	}
	for _, s := range list {
		if s.Owner == "" && s.Is(slug) {
			return s, true
		}
	}
	return Server{}, false
}

func pairsText(pairs []Pair) string {
	var b strings.Builder
	for _, p := range pairs {
		fmt.Fprintf(&b, "- %s: %s\n", p.Name, p.Value)
	}
	return b.String()
}

// candidatesText is the classifier's verdicts for an agent: those that fit first, with what to fill.
func candidatesText(cands []Candidate) string {
	var b strings.Builder
	n := 0
	for _, c := range cands {
		if n == 5 {
			break
		}
		if !c.Fits || c.Excluded {
			continue
		}
		n++
		fmt.Fprintf(&b, "- %s — %s (score %d; + %s", c.Tool, c.Label, c.Score, strings.Join(c.Plus, "; "))
		if len(c.Minus) > 0 {
			fmt.Fprintf(&b, "; − %s", strings.Join(c.Minus, "; "))
		}
		b.WriteString(")")
		var need, cursor []string
		for _, a := range c.Args {
			if a.Cursor {
				t := "{{cursor}}"
				if a.Type == "integer" || a.Type == "number" {
					t = "{{cursor:number}}"
				}
				cursor = append(cursor, a.Name+": \""+t+"\"")
			} else if a.Required {
				need = append(need, a.Name)
			}
		}
		if len(cursor) > 0 {
			b.WriteString(" args " + strings.Join(cursor, ", "))
		}
		if len(need) > 0 {
			b.WriteString("; fill in: " + strings.Join(need, ", "))
		}
		if c.Gateway != nil {
			via, _ := json.Marshal(c.Gateway)
			b.WriteString("; via " + string(via))
		}
		if !c.ReadOnly {
			b.WriteString("; not marked read-only: unmarked true only if the person says it only reads")
		}
		b.WriteString("\n")
	}
	if n == 0 {
		return "No tool of this connection can be a trigger: none lists things and only reads.\n"
	}
	return fmt.Sprintf("%d tool(s) can be a trigger. Use trigger_add with draft true, tool and arguments. Pass the returned recipe to trigger_add to check and save it.\n", n) + b.String()
}

// serverToolNames are the names of a server's tools as it last listed them.
func serverToolNames(srv Server) []string {
	out := make([]string, 0, len(srv.Tools))
	for _, t := range srv.Tools {
		out = append(out, t.Name)
	}
	return out
}

// presetPlan is a ready trigger of the connection filled with the agent's params: a recipe goes the same way as a
// written one (run once, then the card); a webhook asks the webhook planner. A secret field is the page's only.
func (h *Hub) presetPlan(ctx context.Context, srv Server, ref, id string, params map[string]string, name, replace string) (TriggerPlan, error) {
	presets := PresetsFor(srv, serverToolNames(srv))
	p, ok := FindPreset(presets, id)
	if !ok {
		if len(presets) == 0 {
			return TriggerPlan{}, fmt.Errorf("%s has no ready triggers: write a recipe (candidates true)", srv.Slug)
		}
		return TriggerPlan{}, fmt.Errorf("no ready trigger %q of %s.\n%s", id, srv.Slug, presetsText(presets))
	}
	for _, f := range p.Params {
		if f.Secret && strings.TrimSpace(params[f.Name]) != "" {
			return TriggerPlan{}, fmt.Errorf("%s is typed by the person on the page, never passed by an agent: leave it out", f.Name)
		}
	}
	if name == "" {
		name = srv.Name + " · " + p.NameRu
	}
	if p.Webhook != nil {
		if h.Webhooks == nil {
			return TriggerPlan{}, fmt.Errorf("the ready trigger %s is a webhook: the person turns it on in Settings → Connections, on %s's page", id, srv.Name)
		}
		values, err := p.FillWebhook(params)
		if err != nil {
			return TriggerPlan{}, err
		}
		return h.Webhooks(ctx, ref, name, values, p)
	}
	recipe, err := p.FillRecipe(params)
	if err != nil {
		return TriggerPlan{}, err
	}
	plan, err := h.Triggers(ctx, ref, recipe, p.Unmarked, name, replace)
	if err != nil {
		return TriggerPlan{}, err
	}
	plan.Pairs = append([]Pair{{Name: "Ready trigger", Value: p.NameRu}}, plan.Pairs...)
	return plan, nil
}
