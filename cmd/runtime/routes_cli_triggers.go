package main

// CLI triggers for any agent (Antigravity, Codex, Claude Code): list ready trigger presets of the person's
// connected MCP servers and incoming webhooks, and propose adding one with the person's 1-click yes on a card
// in this chat (the same consent card and phone push as `harnessly connector act` and MCP `trigger_add`).
//
//	GET  /api/cli/connectors/presets
//	POST /api/cli/connectors/trigger

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"github.com/ly-solutions/harnessly/internal/connectors/webhook"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
)

type cliPresetParam struct {
	Name     string `json:"name"`
	Label    string `json:"label"`
	Optional bool   `json:"optional,omitempty"`
}

type cliPresetItem struct {
	ID     string           `json:"id"`
	Name   string           `json:"name"`
	NameRu string           `json:"nameRu,omitempty"`
	Kind   string           `json:"kind"` // "recipe" | "webhook"
	Params []cliPresetParam `json:"params,omitempty"`
}

type cliServerPresets struct {
	ID      string          `json:"id"`
	Slug    string          `json:"slug"`
	Name    string          `json:"name"`
	Presets []cliPresetItem `json:"presets"`
}

var standaloneWebhookPresets = []struct {
	id, name, nameRu string
	kinds            []string
}{
	{webhook.PresetGitLab, "GitLab (MR, pipelines, comments)", "GitLab (MR, пайплайны, комментарии)",
		[]string{"pr.opened", "pr.merged", "ci.failed", "ci.job_failed", "comment.created", "issue.assigned"}},
	{webhook.PresetGitHub, "GitHub (PR, reviews, CI, issues)", "GitHub (PR, ревью, CI, задачи)",
		[]string{"pr.opened", "pr.merged", "review.submitted", "ci.failed", "comment.created", "issue.assigned"}},
	{webhook.PresetGrafana, "Grafana alerts", "Алерты Grafana", []string{"alert.firing", "alert.resolved"}},
	{webhook.PresetAlertmanager, "Alertmanager alerts", "Алерты Alertmanager", []string{"alert.firing", "alert.resolved"}},
	{webhook.PresetSentry, "Sentry errors", "Ошибки Sentry", []string{"error.new"}},
	{webhook.PresetJSON, "Generic JSON webhook", "Любой JSON-вебхук", nil},
}

func cliConnectorPresets(w http.ResponseWriter, d deps) {
	ms := mcpFor(d)
	list, _ := ms.List()
	servers := make([]cliServerPresets, 0, len(list))
	for _, srv := range list {
		if srv.Owner != "" {
			continue
		}
		ps := connectionPresets(srv)
		if len(ps) == 0 {
			continue
		}
		items := make([]cliPresetItem, 0, len(ps))
		for _, p := range ps {
			kind := "recipe"
			if p.Webhook != nil {
				kind = "webhook"
			}
			params := make([]cliPresetParam, 0, len(p.Params))
			for _, f := range p.Params {
				params = append(params, cliPresetParam{Name: f.Name, Label: f.Label, Optional: f.Optional})
			}
			items = append(items, cliPresetItem{ID: p.ID, Name: p.Name, NameRu: p.NameRu, Kind: kind, Params: params})
		}
		servers = append(servers, cliServerPresets{ID: srv.ID, Slug: srv.Slug, Name: srv.Name, Presets: items})
	}
	webhooks := make([]cliPresetItem, 0, len(standaloneWebhookPresets))
	for _, wh := range standaloneWebhookPresets {
		webhooks = append(webhooks, cliPresetItem{ID: wh.id, Name: wh.name, NameRu: wh.nameRu, Kind: "webhook"})
	}
	secretJSON(w, http.StatusOK, map[string]any{"servers": servers, "webhooks": webhooks})
}

func cliConnectorTrigger(w http.ResponseWriter, r *http.Request, d deps, svc *connectors.Service, byOf func(*http.Request) connectors.By) {
	var b struct {
		Server      string            `json:"server"`
		Preset      string            `json:"preset"`
		Webhook     string            `json:"webhook"`
		Params      map[string]string `json:"params"`
		TokenSecret string            `json:"tokenSecret"`
		Recipe      json.RawMessage   `json:"recipe"`
		Unmarked    bool              `json:"unmarked"`
		Name        string            `json:"name"`
		Why         string            `json:"why"`
		DryRun      bool              `json:"dryRun"`
		Wait        float64           `json:"wait"`
		ID          string            `json:"id"`
		Notify      string            `json:"notify"`
	}
	if !readSecretBody(r, &b) {
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request"})
		return
	}
	wait := max(min(time.Duration(b.Wait*float64(time.Second)), connectorActWaitMax), 0)
	if b.ID != "" {
		p, err := svc.Wait(r.Context(), b.ID, wait)
		if err != nil {
			connectorRefusal(w, err)
			return
		}
		secretJSON(w, http.StatusOK, map[string]any{"proposal": p})
		return
	}
	if !b.DryRun && strings.TrimSpace(b.Why) == "" {
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-args", "message": "pass --why saying what the person asked for"})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), connectorCallMax)
	defer cancel()

	var (
		plan    mcpconn.TriggerPlan
		title   = "Make a trigger"
		titleRu = "Подключить триггер"
		err     error
	)

	if strings.TrimSpace(b.Webhook) != "" {
		plan, err = planStandaloneWebhook(d, b.Webhook, b.Name, b.Params, b.TokenSecret)
		title, titleRu = "Connect webhook", "Подключить вебхук"
	} else {
		plan, err = planMCPTrigger(ctx, d, b.Server, b.Preset, b.Params, b.Recipe, b.Unmarked, b.Name, b.TokenSecret)
	}
	if err != nil {
		secretJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "said", "message": err.Error()})
		return
	}
	if b.DryRun {
		secretJSON(w, http.StatusOK, map[string]any{"dryRun": true, "name": plan.Name, "found": plan.Found})
		return
	}

	by := byOf(r)
	by.Notify = b.Notify
	if by.Conv == "" {
		secretJSON(w, http.StatusUnprocessableEntity, map[string]string{
			"error":   "said",
			"message": "cannot tell which chat this is, so the confirmation card has nowhere to stand",
		})
		return
	}
	pairs := make([]connectors.Pair, 0, len(plan.Pairs))
	for _, p := range plan.Pairs {
		pairs = append(pairs, connectors.Pair{Name: p.Name, Value: p.Value})
	}
	prop := svc.ProposeRun(plan.Name, connectors.T(title, titleRu), pairs, strings.TrimSpace(b.Why), by, plan.Save)
	agent.Log("info", "connectors: an agent proposed a trigger", agent.F{K: "proposal", V: prop.ID}, agent.F{K: "name", V: plan.Name}, agent.F{K: "conv", V: by.Conv})

	p, err := svc.Wait(r.Context(), prop.ID, wait)
	if err != nil {
		connectorRefusal(w, err)
		return
	}
	secretJSON(w, http.StatusOK, map[string]any{"proposal": p})
}

func planMCPTrigger(ctx context.Context, d deps, server, preset string, params map[string]string, recipe json.RawMessage, unmarked bool, name, tokenSecret string) (mcpconn.TriggerPlan, error) {
	server = strings.TrimSpace(server)
	if server == "" {
		return mcpconn.TriggerPlan{}, fmt.Errorf("pass --server <slug or id> or --webhook <gitlab|github|...>")
	}
	ms := mcpFor(d)
	list, err := ms.List()
	if err != nil {
		return mcpconn.TriggerPlan{}, err
	}
	var srv mcpconn.Server
	found := false
	for _, s := range list {
		if s.Owner != "" {
			continue
		}
		if s.ID == server || s.Is(server) {
			srv, found = s, true
			break
		}
	}
	if !found {
		return mcpconn.TriggerPlan{}, fmt.Errorf("no connected MCP server %q: run harnessly connector presets", server)
	}
	ref := mcpconn.RecipeAccountPrefix + srv.ID

	if strings.TrimSpace(preset) != "" {
		p, ok := presetOf(srv, strings.TrimSpace(preset))
		if !ok {
			return mcpconn.TriggerPlan{}, fmt.Errorf("%s has no ready trigger %q: run harnessly connector presets", srv.Name, preset)
		}
		if strings.TrimSpace(name) == "" {
			name = srv.Name + " · " + p.NameRu
		}
		if p.Webhook != nil {
			pvals := map[string]string{}
			for k, v := range params {
				pvals[k] = v
			}
			if tokenSecret != "" && pvals["token"] == "" {
				tok, err := revealSafeSecret(d, tokenSecret, "webhook trigger "+name)
				if err != nil {
					return mcpconn.TriggerPlan{}, err
				}
				pvals["token"] = tok
			}
			values, err := p.FillWebhook(pvals)
			if err != nil {
				return mcpconn.TriggerPlan{}, err
			}
			return webhookPlanner(d)(ctx, srv.Slug, name, values, p)
		}
		raw, err := p.FillRecipe(params)
		if err != nil {
			return mcpconn.TriggerPlan{}, err
		}
		return triggerPlanner(d)(ctx, ref, raw, p.Unmarked || unmarked, name, "")
	}
	if len(recipe) == 0 {
		return mcpconn.TriggerPlan{}, fmt.Errorf("pass --preset <id> or --recipe <json> (run harnessly connector presets)")
	}
	return triggerPlanner(d)(ctx, ref, recipe, unmarked, name, "")
}

func planStandaloneWebhook(d deps, kind, name string, params map[string]string, tokenSecret string) (mcpconn.TriggerPlan, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	var chosen *struct {
		id, name, nameRu string
		kinds            []string
	}
	for i := range standaloneWebhookPresets {
		if standaloneWebhookPresets[i].id == kind {
			chosen = &standaloneWebhookPresets[i]
			break
		}
	}
	if chosen == nil {
		return mcpconn.TriggerPlan{}, fmt.Errorf("unknown webhook preset %q (try gitlab, github, grafana, alertmanager, sentry, json)", kind)
	}
	values := map[string]string{"preset": chosen.id}
	for k, v := range params {
		if v == "" {
			continue
		}
		switch k {
		case "service":
			values["serviceURL"] = v
		case "token":
			values["apiToken"] = v
		default:
			values[k] = v
		}
	}
	if strings.TrimSpace(name) == "" {
		if t := values["target"]; t != "" {
			name = chosen.nameRu + " · " + t
		} else {
			name = chosen.nameRu
		}
	}
	if tokenSecret != "" && values["apiToken"] == "" {
		tok, err := revealSafeSecret(d, tokenSecret, "webhook "+name)
		if err != nil {
			return mcpconn.TriggerPlan{}, err
		}
		values["apiToken"] = tok
	}
	p := mcpconn.TriggerPreset{
		ID:      chosen.id,
		Name:    chosen.name,
		NameRu:  chosen.nameRu,
		Webhook: &mcpconn.WebhookPreset{Preset: chosen.id, Kinds: chosen.kinds},
	}
	return webhookPlanner(d)(context.Background(), chosen.id, name, values, p)
}

func revealSafeSecret(d deps, name, title string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil
	}
	vals, err := safeFor(d).store.Reveal([]string{name}, secrets.Use{Title: title})
	if err != nil {
		return "", fmt.Errorf("could not read safe secret %q: %v", name, err)
	}
	tok := strings.TrimSpace(vals[name])
	if tok == "" {
		return "", fmt.Errorf("safe secret %q is empty", name)
	}
	return tok, nil
}
