package main

// Triggers of an MCP connection (docs/connectors.md «MCP recipe»): which of its tools can be a trigger (a
// classifier, no model, nothing called), a draft recipe of one (its tool called once, only when asked), a check of a
// recipe (run once, the newest things as they will be events), and the trigger made: a connection of the connector
// mcp-recipe. The page's session only; an agent makes a trigger through the hub's trigger_add, which the person
// confirms on a card.
//
//	GET  <platform>/mcp/<id>/triggers         {candidates}
//	POST <platform>/mcp/<id>/triggers/draft   {tool, via, description, args, cursorArg, cursorNumber, unmarked} → {recipe, samples}
//	POST <platform>/mcp/<id>/triggers/try     {recipe, unmarked, replace} → {samples, preview?}
//	POST <platform>/mcp/<id>/triggers         {recipe, unmarked, name, replace, preview?} → {connection}
//	POST <platform>/mcp/<id>/triggers/preset  a ready trigger turned on (routes_mcp_presets.go)

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// saveTrigger makes the trigger: a connection of the connector mcp-recipe whose check runs the recipe once more. With
// replace it is a new version of that trigger: its recipe changes, its cursor and memo stay.
func saveTrigger(ctx context.Context, d deps, slug string, r mcprecipe.Recipe, unmarked bool, name, replace string, previous map[string]string) (connectors.Conn, error) {
	raw, err := json.Marshal(r)
	if err != nil {
		return connectors.Conn{}, err
	}
	allow := "no"
	if unmarked {
		allow = "yes"
	}
	values := map[string]string{"server": slug, "recipe": string(raw), "unmarked": allow}
	if replace != "" {
		return connectorsFor(d).ReconfigureIfConfig(ctx, replace, values, previous)
	}
	if strings.TrimSpace(name) == "" {
		name = slug + " · " + r.Trigger
	}
	return connectorsFor(d).ConnectNew(ctx, mcprecipe.ID, name, values, strings.HasPrefix(slug, mcpconn.RecipeAccountPrefix) && os.Getenv("RUNTIME_HUB_CUTOVER_NEW") != "off")
}

// nextVersion is the recipe as the new version of the trigger replace: its version one more than the kept one's, and
// what changed for the card — the script above all, which only the person's yes lets run.
func nextVersion(d deps, slug string, r mcprecipe.Recipe, replace string) (mcprecipe.Recipe, []mcpconn.Pair, map[string]string, error) {
	if replace == "" {
		if r.Version == 0 {
			r.Version = 1
		}
		var pairs []mcpconn.Pair
		if r.Script != "" {
			pairs = append(pairs, mcpconn.Pair{Name: "Script", Value: fmt.Sprintf("%d bytes, %s", len(r.Script), scriptHash(r.Script))})
		}
		return r, pairs, nil, nil
	}
	c, err := connectorsFor(d).Get(replace)
	if err != nil || c.Connector != mcprecipe.ID {
		return r, nil, nil, fmt.Errorf("no trigger %q to replace", replace)
	}
	if c.Config["server"] != slug {
		return r, nil, nil, fmt.Errorf("the trigger %q polls %s, not %s", replace, c.Config["server"], slug)
	}
	var old mcprecipe.Recipe
	_ = json.Unmarshal([]byte(c.Config["recipe"]), &old)
	r.Version = max(old.Version, 1) + 1
	pairs := []mcpconn.Pair{{Name: "Trigger replaced", Value: c.Name}, {Name: "Version", Value: fmt.Sprintf("%d → %d", max(old.Version, 1), r.Version)}}
	switch {
	case old.Script != r.Script && r.Script == "":
		pairs = append(pairs, mcpconn.Pair{Name: "Script", Value: "removed"})
	case old.Script != r.Script:
		pairs = append(pairs, mcpconn.Pair{Name: "Script", Value: fmt.Sprintf("changed: %s → %s", scriptHash(old.Script), scriptHash(r.Script))})
	}
	return r, pairs, c.Config, nil
}

func scriptHash(s string) string {
	if s == "" {
		return "none"
	}
	sum := sha256.Sum256([]byte(s))
	return "sha256:" + hex.EncodeToString(sum[:6])
}

func samplesText(samples []mcprecipe.Sample) string {
	if len(samples) == 0 {
		return "The dry run found nothing now: events come with the next new things.\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The newest things, as they will be events:\n")
	for _, s := range samples {
		line := "- " + s.ID
		if !s.At.IsZero() {
			line += " · " + s.At.UTC().Format("2006-01-02 15:04")
		}
		if s.Actor != "" {
			line += " · " + s.Actor
		}
		if s.Title != "" {
			line += " · «" + s.Title + "»"
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// triggerPlanner validates a recipe and prepares the confirmation card.
func triggerPlanner(d deps) mcpconn.TriggerPlanner {
	return func(ctx context.Context, ref string, raw json.RawMessage, unmarked bool, name, replace string) (mcpconn.TriggerPlan, error) {
		var r mcprecipe.Recipe
		if err := json.Unmarshal(raw, &r); err != nil {
			return mcpconn.TriggerPlan{}, fmt.Errorf("the recipe is not JSON of a recipe: %v", err)
		}
		r, versionPairs, previous, err := nextVersion(d, ref, r, replace)
		if err != nil {
			return mcpconn.TriggerPlan{}, err
		}
		label, shortName := ref, ref
		previewContext := func(ctx context.Context) context.Context { return ctx }
		if id, exact := strings.CutPrefix(ref, mcpconn.RecipeAccountPrefix); exact {
			ms := mcpFor(d)
			srv, err := ms.GetExact(id)
			if err != nil {
				return mcpconn.TriggerPlan{}, err
			}
			pin, err := ms.PinAccount(ctx, id)
			if err != nil {
				return mcpconn.TriggerPlan{}, err
			}
			shortName, label = srv.Name, srv.Name+" · mcp-"+id
			previewContext = func(ctx context.Context) context.Context { return pin.Context(mcprecipe.WithMCP(ctx, ms)) }
		}
		ctx = previewContext(ctx)
		samples, err := mcprecipe.Verify(ctx, ref, r, unmarked)
		if err != nil {
			return mcpconn.TriggerPlan{}, fmt.Errorf("%s", connectors.Say(err))
		}
		if err := mcpconn.CheckPinnedAccount(ctx); err != nil {
			return mcpconn.TriggerPlan{}, err
		}
		mode := r.Mode
		if mode == "" {
			mode = "digest"
		}
		every := r.Every
		if every == "" {
			every = "10m"
		}
		tool := r.Tool
		if r.Via != nil {
			tool += " (through " + r.Via.Call + ")"
		}
		if r.Path != "" {
			tool = "GET " + r.Path
		}
		if name == "" {
			name = shortName + " · " + r.Trigger
		}
		pairs := []mcpconn.Pair{{Name: "Connection", Value: label}, {Name: "Tool", Value: tool}, {Name: "Trigger", Value: r.Trigger},
			{Name: "Every", Value: every}, {Name: "Mode", Value: mode}, {Name: "Found now", Value: fmt.Sprintf("%d", len(samples))}}
		if len(samples) > 0 && samples[0].Title != "" {
			pairs = append(pairs, mcpconn.Pair{Name: "Newest", Value: samples[0].Title})
		}
		if unmarked {
			pairs = append(pairs, mcpconn.Pair{Name: "Not marked read-only", Value: "allowed"})
		}
		if len(r.Watch) > 0 {
			pairs = append(pairs, mcpconn.Pair{Name: "Watch", Value: strings.Join(r.Watch, ", ")})
		}
		if replace == "" && strings.HasPrefix(ref, mcpconn.RecipeAccountPrefix) && connectorsFor(d).Hub != nil && os.Getenv("RUNTIME_HUB_CUTOVER_NEW") != "off" {
			pairs = append(pairs, mcpconn.Pair{Name: "Storage", Value: "Hub: trigger definition and cursor. The selected account stays on its machine."})
		}
		pairs = append(pairs, versionPairs...)
		return mcpconn.TriggerPlan{Name: name, Pairs: pairs, Found: samplesText(samples),
			Save: func(ctx context.Context) (string, error) {
				ctx = previewContext(ctx)
				if err := mcpconn.CheckPinnedAccount(ctx); err != nil {
					return "", err
				}
				c, err := saveTrigger(ctx, d, ref, r, unmarked, name, replace, previous)
				if err != nil {
					return "", fmt.Errorf("%s", connectors.Say(err))
				}
				agent.Log("info", "mcp: a trigger made", agent.F{K: "connection", V: c.ID}, agent.F{K: "server", V: ref})
				if replace != "" {
					return fmt.Sprintf("The trigger %q (connection %s) runs version %d now.", c.Name, c.ID, r.Version), nil
				}
				return fmt.Sprintf("Made the trigger %q (connection %s): every new thing of %s is an event of the journal, mode %s; the person changes it on /events → Triggers.", name, c.ID, r.Tool, mode), nil
			}}, nil
	}
}

// mcpTriggersRoute is <platform>/mcp/<id>/triggers[/draft|/try].
func mcpTriggersRoute(w http.ResponseWriter, r *http.Request, d deps, ms *mcpconn.Service, id, sub string, ctxOf func(*http.Request) (context.Context, context.CancelFunc)) {
	strict := pageFeatures(os.Getenv("RUNTIME_WEB_FEATURES"))["unified-connections"]
	lookup, candidates := ms.Get, ms.Candidates
	if strict {
		lookup, candidates = ms.GetExact, ms.CandidatesExact
	}
	srv, err := lookup(id)
	if err != nil {
		mcpRefusal(w, err, nil)
		return
	}
	ref := srv.Slug
	if strict {
		ref = mcpconn.RecipeAccountPrefix + srv.ID
		if !srv.Enabled || srv.State == mcpconn.StateSignIn || srv.State == mcpconn.StateDenied {
			mcpRefusal(w, mcpconn.ErrSignInRequired, nil)
			return
		}
		if srv.Owner != "" {
			mcpRefusal(w, mcpconn.ErrNotFound, nil)
			return
		}
	}
	ctx, cancel := ctxOf(r)
	defer cancel()
	if strict {
		ctx = mcprecipe.WithMCP(ctx, ms)
	}
	said := func(err error) {
		connJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "said", "message": connectors.Say(err)})
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		cands, err := candidates(ctx, id)
		if err != nil {
			mcpRefusal(w, err, nil)
			return
		}
		traceCandidates(srv, cands)
		connJSON(w, http.StatusOK, map[string]any{"candidates": cands, "presets": connectionPresets(srv)})
	case sub == "preset" && r.Method == http.MethodPost:
		presetRoute(w, r, ctx, d, ms, srv, ref)
	case sub == "draft" && r.Method == http.MethodPost:
		var in mcprecipe.DraftInput
		if !readSecretBody(r, &in) || in.Tool == "" {
			connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		in.Server = ref
		recipe, samples, err := mcprecipe.Draft(ctx, in)
		if err != nil {
			said(err)
			return
		}
		connJSON(w, http.StatusOK, map[string]any{"recipe": recipe, "samples": nonNilSamples(samples)})
	case sub == "try" && r.Method == http.MethodPost:
		var b triggerPageInput
		if !readSecretBody(r, &b) {
			connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		recipe := b.Recipe
		var preview triggerPagePreview
		if strict {
			versioned, _, previous, err := nextVersion(d, ref, recipe, b.Replace)
			if err != nil {
				said(err)
				return
			}
			pin, err := ms.PinAccount(ctx, srv.ID)
			if err != nil {
				said(err)
				return
			}
			ctx = pin.Context(ctx)
			recipe = versioned
			preview = triggerPagePreview{service: ms, ref: ref, input: b.fingerprint(), pin: pin, version: recipe.Version, previous: previous}
		}
		samples, err := mcprecipe.Try(ctx, ref, recipe, b.Unmarked)
		if err == nil {
			err = mcpconn.CheckPinnedAccount(ctx)
		}
		if err != nil {
			said(err)
			return
		}
		out := map[string]any{"samples": nonNilSamples(samples)}
		if strict {
			out["preview"] = keepTriggerPagePreview(preview)
			w.Header().Set("Cache-Control", "no-store")
		}
		connJSON(w, http.StatusOK, out)
	case sub == "" && r.Method == http.MethodPost:
		var b triggerPageInput
		if !readSecretBody(r, &b) {
			connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
			return
		}
		recipe := b.Recipe
		var previous map[string]string
		if strict {
			preview, ok := takeTriggerPagePreview(ms, ref, b)
			if !ok {
				connJSON(w, http.StatusConflict, map[string]string{"error": "preview-required", "message": "Check the current recipe and account before saving."})
				return
			}
			ctx = preview.pin.Context(ctx)
			if err := mcpconn.CheckPinnedAccount(ctx); err != nil {
				said(err)
				return
			}
			recipe.Version, previous = preview.version, preview.previous
		} else {
			versioned, _, _, err := nextVersion(d, ref, recipe, b.Replace)
			if err != nil {
				said(err)
				return
			}
			recipe = versioned
		}
		name := b.Name
		if strict && strings.TrimSpace(name) == "" {
			name = srv.Name + " · " + recipe.Trigger
		}
		c, err := saveTrigger(ctx, d, ref, recipe, b.Unmarked, name, b.Replace, previous)
		if err != nil {
			said(err)
			return
		}
		agent.Log("info", "mcp: a trigger made on the page", agent.F{K: "connection", V: c.ID}, agent.F{K: "server", V: srv.Slug})
		connJSON(w, http.StatusOK, map[string]any{"connection": c})
	default:
		connJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
	}
}

func nonNilSamples(s []mcprecipe.Sample) []mcprecipe.Sample {
	if s == nil {
		return []mcprecipe.Sample{}
	}
	return s
}

// traceCandidates writes the classifier's reasons to the developer mode's trace, under the MCP connection.
func traceCandidates(srv mcpconn.Server, cands []mcpconn.Candidate) {
	if !connectors.Trace.On() {
		return
	}
	fits := 0
	for _, c := range cands {
		if c.Fits {
			fits++
		}
	}
	connectors.Trace.Add("mcp:"+srv.Slug, "classify", connectors.TraceInfo,
		fmt.Sprintf("%s: %d of %d tools can be a trigger", srv.Name, fits, len(cands)), cands)
}

func triggerDrafter(d deps) mcpconn.TriggerDrafter {
	return func(ctx context.Context, ref string, candidate mcpconn.Candidate, args map[string]any, unmarked bool) (any, error) {
		in := mcprecipe.DraftInput{
			Server: ref, Tool: candidate.Tool, Description: candidate.Description,
			Via: candidate.Gateway, Args: args, Unmarked: unmarked,
		}
		for _, arg := range candidate.Args {
			if arg.Cursor {
				in.CursorArg = arg.Name
				in.CursorNumber = arg.Type == "number" || arg.Type == "integer"
				break
			}
		}
		recipe, samples, err := mcprecipe.Draft(mcprecipe.WithMCP(ctx, mcpFor(d)), in)
		if err != nil {
			return nil, err
		}
		problems := []string{}
		if recipe.Title == "" {
			problems = append(problems, "No title field was found")
		}
		if in.CursorArg != "" && recipe.Strategy != "cursor" {
			problems = append(problems, "The response has no compatible cursor. The recipe uses "+recipe.Strategy)
		}
		return map[string]any{"recipe": recipe, "samples": samples, "preview": samplesText(samples), "problems": problems}, nil
	}
}
