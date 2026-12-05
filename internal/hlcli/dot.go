package hlcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// The hub's Dot: its worker reports the run's result with `dot report`, the one way out a read-only run has.
// The report goes only to this machine's agent (127.0.0.1, its port), with the run's one-time token; the agent hands it
// to the hub, which checks the token and the machine.
//
// The run's variables stand under the runtime's prefix (HARNESS_ or another, internal/hub/dot workerEnv): <p>DOT_RUNID,
// <p>DOT_TOKEN, and <p>DOT_PORT_ENV, the name of the variable the agent put its port in.

const (
	dotRunSuffix   = "DOT_RUNID"
	dotDefaultPort = "AGENT_REPORT_PORT"
)

// dotRun finds the run's id, token and the agent's port in the environment.
func (c *cli) dotRun() (runID, token, port string, err error) {
	environ := c.env.Environ
	if environ == nil {
		environ = os.Environ
	}
	prefix := ""
	for _, kv := range environ() {
		k, v, _ := strings.Cut(kv, "=")
		if strings.HasSuffix(k, dotRunSuffix) && v != "" {
			prefix, runID = strings.TrimSuffix(k, dotRunSuffix), v
			break
		}
	}
	if runID == "" {
		return "", "", "", fmt.Errorf("dot report runs only in a Dot run: no *%s in the environment", dotRunSuffix)
	}
	token = c.env.Getenv(prefix + "DOT_TOKEN")
	portEnv := c.env.Getenv(prefix + "DOT_PORT_ENV")
	if portEnv == "" {
		portEnv = dotDefaultPort
	}
	port = c.env.Getenv(portEnv)
	if n, perr := strconv.Atoi(port); perr != nil || n <= 0 || n > 65535 {
		return "", "", "", fmt.Errorf("dot report runs only in a Dot run: %s holds no port", portEnv)
	}
	if token == "" {
		return "", "", "", fmt.Errorf("dot report runs only in a Dot run: %sDOT_TOKEN is not set", prefix)
	}
	return runID, token, port, nil
}

func (c *cli) dot(args []string) error {
	if len(args) == 0 {
		return usageErr("dot needs a subcommand: watch, report, replay or replay-result")
	}
	switch args[0] {
	case "help", "-h", "--help":
		c.out("%s\n", commandHelp["dot"])
		return nil
	case "watch":
		text := strings.TrimSpace(strings.Join(args[1:], " "))
		if text == "" {
			return usageErr("harnessly dot watch PHRASE")
		}
		raw, err := c.request("POST", "/api/cli/dot/watch", nil, map[string]string{"text": text})
		if err != nil {
			return err
		}
		if c.json {
			c.printRaw(raw)
		} else {
			c.out("Дот проверяет источник и фильтр. Итог появится в Повестке.\n")
		}
		return nil
	case "replay", "replay-result":
		return c.dotReplay(args[0], args[1:])
	case "report":
		return c.dotReport(args[1:])
	}
	return usageErr("unknown dot command %q", args[0])
}

func (c *cli) dotReplay(op string, args []string) error {
	f, err := parseFlags(args, map[string]string{"from": "from", "to": "to", "ref": "ref", "sources": "sources", "set": "set", "against": "against", "check": "check"})
	if err != nil {
		return err
	}
	check := f.values["check"]
	if check != "" && (op != "replay-result" || check != "expected") {
		return usageErr("--check expected needs replay-result")
	}
	var body any
	if op == "replay" {
		if len(f.pos) != 0 || f.values["from"] == "" || f.values["to"] == "" {
			return usageErr("harnessly dot replay --from RFC3339 --to RFC3339 [--ref VERSION] [--sources A,B] [--set synthetic:day-v1]")
		}
		var sources []string
		for _, source := range strings.Split(f.values["sources"], ",") {
			if source = strings.TrimSpace(source); source != "" {
				sources = append(sources, source)
			}
		}
		body = map[string]any{"from": f.values["from"], "to": f.values["to"], "ref": f.values["ref"], "set": f.values["set"], "sources": sources}
	} else {
		if len(f.pos) != 1 {
			return usageErr("harnessly dot replay-result ID [--against live|ID] [--check expected]")
		}
		body = map[string]string{"id": f.pos[0], "against": f.values["against"]}
	}
	raw, err := c.request("POST", "/api/cli/dot/"+op, nil, body)
	if err != nil {
		return err
	}
	c.printRaw(raw)
	if check != "" {
		var output struct {
			Replay struct {
				Status  string
				Dataset string
			}
			Stats map[string]int
		}
		if err := json.Unmarshal(raw, &output); err != nil {
			return err
		}
		if output.Replay.Status != "done" || !strings.HasPrefix(output.Replay.Dataset, "synthetic:") || output.Stats["unverified"] > 0 || output.Stats["regressions"] > 0 {
			return fail("synthetic replay is incomplete or differs from the expected results")
		}
	}
	return nil
}

func (c *cli) dotReport(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		c.out("%s\n", commandHelp["dot"])
		return nil
	}
	f, err := parseFlags(args, map[string]string{
		"summary":            "summary",
		"s":                  "summary",
		"outcome":            "outcome",
		"body":               "body",
		"error":              "error",
		"watch-title":        "watch-title",
		"watch-kind":         "watch-kind",
		"watch-wake":         "watch-wake",
		"watch-ref":          "watch-ref",
		"watch-notes":        "watch-notes",
		"watch-parent":       "watch-parent",
		"watch-parent-title": "watch-parent-title",
		"doc":                "doc",
		"result":             "result",
		"state":              "state",
		"watch-plan":         "watch-plan",
		"watch-done":         "watch-done",
		"draft":              "draft",
		"draft-title":        "draft-title",
		"draft-target":       "draft-target",
		"area":               "area",
		"importance":         "importance",
		"why":                "why",
	})
	if err != nil {
		return err
	}
	if len(f.pos) > 0 {
		return usageErr("dot report takes no words besides its options: --summary TEXT [--outcome quiet|urgent] [--body TEXT] [--watch-title TEXT --watch-wake TIME] [--watch-done ID] [--draft TEXT]")
	}
	outcome := strings.ToLower(strings.TrimSpace(f.values["outcome"]))
	switch outcome {
	case "", "quiet", "urgent", "start_task", "thread_summary":
	default:
		return usageErr("--outcome is quiet, urgent, start_task, or thread_summary")
	}
	summary := strings.TrimSpace(f.values["summary"])
	if summary == "" && outcome != "quiet" {
		return usageErr("dot report needs --summary: one line of what the run found")
	}
	runID, token, port, err := c.dotRun()
	if err != nil {
		return err
	}

	var artifacts []map[string]any
	if area := strings.ToLower(strings.TrimSpace(f.values["area"])); area != "" {
		if area != "work" && area != "life" {
			return usageErr("--area is work or life")
		}
		artifacts = append(artifacts, map[string]any{"kind": "area", "value": area})
	}
	if raw := strings.TrimSpace(f.values["importance"]); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 5 {
			return usageErr("--importance is 1 to 5")
		}
		artifacts = append(artifacts, map[string]any{"kind": "importance", "value": n, "why": strings.TrimSpace(f.values["why"])})
	}
	if raw := f.values["result"]; raw != "" {
		var result map[string]any
		if len(raw) > widgetcatalog.MaxTreeBytes || json.Unmarshal([]byte(raw), &result) != nil || (result["kind"] == nil && !widgetcatalog.IsWidget(result)) {
			return usageErr("--result expects a widget: a tree of primitives with a card root {\"type\":\"card\",\"props\":{...},\"children\":[...]}, a catalog block {\"type\":T,\"version\":1,\"props\":{...}} (or the old JSON with kind), up to 32 KiB")
		}
		if widgetcatalog.IsTree(result) {
			if findings := widgetcatalog.CheckTree(result); len(findings) > 0 {
				return usageErr("--result refused, fix the widget and report again:\n%s", widgetcatalog.Format(findings))
			}
		} else if widgetcatalog.Envelope(result) {
			if findings := widgetcatalog.Check(result); len(findings) > 0 {
				return usageErr("--result refused, fix the fields and report again:\n%s", widgetcatalog.Format(findings))
			}
		}
		if result["kind"] == "widget" {
			if err := c.saveDotWidget(result, runID); err != nil {
				return err
			}
		}
		artifacts = append(artifacts, map[string]any{"kind": "dot_result", "result": result})
	}
	if raw := f.values["watch-plan"]; raw != "" {
		var plan map[string]any
		if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &plan) != nil || plan == nil {
			return usageErr("--watch-plan must be a JSON object up to 64 KiB")
		}
		artifacts = append(artifacts, map[string]any{"kind": "watch_plan", "plan": plan})
	}
	if doc := strings.TrimSpace(f.values["doc"]); doc != "" {
		if !strings.HasPrefix(doc, "https://") {
			return usageErr("--doc expects an HTTPS document URL")
		}
		artifacts = append(artifacts, map[string]any{"kind": "doc", "title": "Открыть документ", "url": doc})
	}
	if wt := strings.TrimSpace(f.values["watch-title"]); wt != "" {
		wk := strings.ToLower(strings.TrimSpace(f.values["watch-kind"]))
		if wk == "" {
			wk = "reminder"
		}
		item := map[string]any{
			"kind":      "watch_upsert",
			"watchKind": wk,
			"title":     wt,
		}
		if wake := strings.TrimSpace(f.values["watch-wake"]); wake != "" {
			item["wake"] = wake
		}
		if ref := strings.TrimSpace(f.values["watch-ref"]); ref != "" {
			item["externalRef"] = ref
		}
		if notes := strings.TrimSpace(f.values["watch-notes"]); notes != "" {
			item["notes"] = notes
		}
		if parent := strings.TrimSpace(f.values["watch-parent"]); parent != "" {
			if strings.HasPrefix(parent, "dw_") {
				item["parentId"] = parent
			} else {
				item["parentRef"] = parent
			}
		}
		if ptitle := strings.TrimSpace(f.values["watch-parent-title"]); ptitle != "" {
			item["parentTitle"] = ptitle
		}
		artifacts = append(artifacts, item)
	}
	if wd := strings.TrimSpace(f.values["watch-done"]); wd != "" {
		artifacts = append(artifacts, map[string]any{
			"kind": "watch_done",
			"id":   wd,
		})
	}
	if dr := strings.TrimSpace(f.values["draft"]); dr != "" {
		d := map[string]any{
			"kind": "draft",
			"body": dr,
		}
		if dt := strings.TrimSpace(f.values["draft-title"]); dt != "" {
			d["title"] = dt
		}
		if dtg := strings.TrimSpace(f.values["draft-target"]); dtg != "" {
			d["target"] = dtg
		}
		artifacts = append(artifacts, d)
	}

	payload := map[string]any{
		"runId":   runID,
		"summary": summary,
		"outcome": outcome,
		"body":    f.values["body"],
		"error":   f.values["error"],
	}
	if state, ok := f.values["state"]; ok {
		payload["state"] = state
	}
	if len(artifacts) > 0 {
		payload["artifacts"] = artifacts
	}

	body, _ := json.Marshal(payload)
	req, err := http.NewRequest(http.MethodPost, "http://127.0.0.1:"+port+"/automations/report", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Result-Token", token)
	client := c.env.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("the machine's agent did not take the report: %w", err)
	}
	defer res.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	if res.StatusCode >= 300 {
		return fmt.Errorf("the machine's agent refused the report (%d): %s", res.StatusCode, strings.TrimSpace(string(answer)))
	}
	if c.json {
		c.out("%s\n", strings.TrimSpace(string(answer)))
		return nil
	}
	c.out("reported\n")
	return nil
}

// saveDotWidget stores a generated fallback in the current worker chat's widget sandbox.
// The hub report carries its identifier and no executable markup.
func (c *cli) saveDotWidget(result map[string]any, runID string) error {
	session := c.env.Session()
	if session == "" {
		return errNoPane
	}
	html, _ := result["html"].(string)
	if strings.TrimSpace(html) == "" {
		return usageErr("widget result needs HTML")
	}
	title, _ := result["title"].(string)
	if strings.TrimSpace(title) == "" {
		title = "Результат Дота"
	}
	css, _ := result["css"].(string)
	js, _ := result["js"].(string)
	sum := sha256.Sum256([]byte(runID))
	widget, err := c.saveChatWidget(map[string]any{
		"session": session, "kind": "html", "id": fmt.Sprintf("dot-%x", sum[:8]), "title": title,
		"html": html, "css": css, "script": js, "data": result["data"],
	})
	if err != nil {
		return err
	}
	result["widgetId"] = widget.ID
	delete(result, "html")
	delete(result, "css")
	delete(result, "js")
	delete(result, "data")
	return nil
}
