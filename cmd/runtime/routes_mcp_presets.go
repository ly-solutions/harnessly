package main

// Ready triggers of an MCP connection (docs/connectors.md «Ready triggers»): the presets of its catalog entry
// (or of the entry whose signature tools it has). The page turns one on with a button and its form; an agent with
// trigger_add preset, which the person confirms on a card. A recipe preset becomes a trigger of the connector
// mcp-recipe like a written one; a webhook preset becomes a connection of the incoming webhook connector.
//
//	POST <platform>/mcp/<id>/triggers/preset  {preset, params, name, dryRun} → {connection} | {samples}

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/mcprecipe"
	"github.com/ly-solutions/harnessly/internal/connectors/webhook"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
)

// connectWebhook makes the webhook connection of a preset; the answer says where its address is.
func connectWebhook(ctx context.Context, d deps, name string, values map[string]string, p mcpconn.TriggerPreset) (connectors.Conn, string, error) {
	c, err := connectorsFor(d).Connect(ctx, webhook.ID, name, values)
	if err != nil {
		return connectors.Conn{}, "", fmt.Errorf("%s", connectors.Say(err))
	}
	note := fmt.Sprintf("Made the webhook %q (connection %s). Its address is on its card in Settings → Connections", c.Name, c.ID)
	if values["target"] != "" && values["apiToken"] != "" {
		note += "; it registers itself in " + values["target"]
	} else {
		note += ": paste it into the service's webhook settings"
	}
	if len(p.Webhook.Kinds) > 0 {
		note += ". Its events: " + strings.Join(p.Webhook.Kinds, ", ")
	}
	return c, note + ".", nil
}

// webhookPlanner is trigger_add's for a preset that is a webhook: the card says what will be made, the yes makes it.
func webhookPlanner(d deps) mcpconn.WebhookPlanner {
	return func(_ context.Context, slug, name string, values map[string]string, p mcpconn.TriggerPreset) (mcpconn.TriggerPlan, error) {
		pairs := []mcpconn.Pair{{Name: "Ready trigger", Value: p.NameRu}, {Name: "Connection", Value: slug},
			{Name: "Kind", Value: "incoming webhook · " + p.Webhook.Preset}}
		if values["target"] != "" {
			pairs = append(pairs, mcpconn.Pair{Name: "Repository", Value: values["target"]})
		}
		if len(p.Webhook.Kinds) > 0 {
			pairs = append(pairs, mcpconn.Pair{Name: "Events", Value: strings.Join(p.Webhook.Kinds, ", ")})
		}
		return mcpconn.TriggerPlan{Name: name, Pairs: pairs,
			Found: "A webhook polls nothing: events come when the service sends them.\n",
			Save: func(ctx context.Context) (string, error) {
				_, note, err := connectWebhook(ctx, d, name, values, p)
				return note, err
			}}, nil
	}
}

// presetOf is the connection's ready trigger id.
func presetOf(srv mcpconn.Server, id string) (mcpconn.TriggerPreset, bool) {
	names := make([]string, 0, len(srv.Tools))
	for _, t := range srv.Tools {
		names = append(names, t.Name)
	}
	return mcpconn.FindPreset(mcpconn.PresetsFor(srv, names), id)
}

// connectionPresets are the ready triggers the page shows for the connection.
func connectionPresets(srv mcpconn.Server) []mcpconn.TriggerPreset {
	names := make([]string, 0, len(srv.Tools))
	for _, t := range srv.Tools {
		names = append(names, t.Name)
	}
	if ps := mcpconn.PresetsFor(srv, names); ps != nil {
		return ps
	}
	return []mcpconn.TriggerPreset{}
}

// presetRoute turns a ready trigger on from the page: the person's own button is the confirmation.
func presetRoute(w http.ResponseWriter, r *http.Request, ctx context.Context, d deps, ms *mcpconn.Service, srv mcpconn.Server, ref string) {
	var b struct {
		Preset string            `json:"preset"`
		Params map[string]string `json:"params"`
		Name   string            `json:"name"`
		DryRun bool              `json:"dryRun"`
	}
	if !readSecretBody(r, &b) || b.Preset == "" {
		connJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
		return
	}
	said := func(msg string) {
		connJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "said", "message": msg})
	}
	p, ok := presetOf(srv, b.Preset)
	if !ok {
		said(fmt.Sprintf("%s has no ready trigger %q", srv.Name, b.Preset))
		return
	}
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = srv.Name + " · " + p.NameRu
	}
	if p.Webhook != nil {
		values, err := p.FillWebhook(b.Params)
		if err != nil {
			said(err.Error())
			return
		}
		if b.DryRun {
			connJSON(w, http.StatusOK, map[string]any{"samples": []mcprecipe.Sample{}})
			return
		}
		c, note, err := connectWebhook(ctx, d, name, values, p)
		if err != nil {
			said(err.Error())
			return
		}
		agent.Log("info", "mcp: a ready webhook trigger made on the page", agent.F{K: "connection", V: c.ID}, agent.F{K: "server", V: srv.Slug})
		connJSON(w, http.StatusOK, map[string]any{"connection": c, "note": note})
		return
	}
	raw, err := p.FillRecipe(b.Params)
	if err != nil {
		said(err.Error())
		return
	}
	var recipe mcprecipe.Recipe
	if err := json.Unmarshal(raw, &recipe); err != nil {
		said(err.Error())
		return
	}
	// Keep the sign-in used for this click through the dry run and the connector's final check before saving.
	if id, exact := strings.CutPrefix(ref, mcpconn.RecipeAccountPrefix); exact {
		pin, err := ms.PinAccount(ctx, id)
		if err != nil {
			said(connectors.Say(err))
			return
		}
		ctx = pin.Context(ctx)
	}
	samples, err := mcprecipe.Try(ctx, ref, recipe, p.Unmarked)
	if err == nil {
		err = mcpconn.CheckPinnedAccount(ctx)
	}
	if err != nil {
		said(connectors.Say(err))
		return
	}
	if b.DryRun {
		connJSON(w, http.StatusOK, map[string]any{"samples": nonNilSamples(samples), "recipe": recipe})
		return
	}
	recipe, _, _, err = nextVersion(d, ref, recipe, "")
	if err != nil {
		said(err.Error())
		return
	}
	c, err := saveTrigger(ctx, d, ref, recipe, p.Unmarked, name, "", nil)
	if err != nil {
		said(connectors.Say(err))
		return
	}
	agent.Log("info", "mcp: a ready trigger made on the page", agent.F{K: "connection", V: c.ID}, agent.F{K: "server", V: srv.Slug}, agent.F{K: "preset", V: p.ID})
	connJSON(w, http.StatusOK, map[string]any{"connection": c, "samples": nonNilSamples(samples)})
}
