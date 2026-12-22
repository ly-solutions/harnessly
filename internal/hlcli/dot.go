package hlcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/ly-solutions/harnessly/internal/connectors"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/dotsignal"
	"github.com/ly-solutions/harnessly/internal/hubproto"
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
	dotDefaultPort = "HARNESS_AGENT_REPORT_PORT"
	dotLegacyPort  = "AGENT_REPORT_PORT"
)

// dotRun finds the run's id, token and the agent's port in the environment.
func (c *cli) dotRun() (runID, token, port string, checkFeed bool, err error) {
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
		return "", "", "", false, fmt.Errorf("dot report runs only in a Dot run: no *%s in the environment", dotRunSuffix)
	}
	token = c.env.Getenv(prefix + "DOT_TOKEN")
	portEnv := c.env.Getenv(prefix + "DOT_PORT_ENV")
	if portEnv == "" {
		portEnv = dotDefaultPort
	}
	port = c.env.Getenv(portEnv)
	if port == "" && portEnv == dotDefaultPort {
		port = c.env.Getenv(dotLegacyPort)
	}
	if n, perr := strconv.Atoi(port); perr != nil || n <= 0 || n > 65535 {
		return "", "", "", false, fmt.Errorf("dot report runs only in a Dot run: %s holds no port", portEnv)
	}
	if token == "" {
		return "", "", "", false, fmt.Errorf("dot report runs only in a Dot run: %sDOT_TOKEN is not set", prefix)
	}
	return runID, token, port, c.env.Getenv(prefix+dotreport.EnvSuffix) == "1", nil
}

func (c *cli) dot(args []string) error {
	if len(args) == 0 {
		return usageErr("dot needs a subcommand: watch, report, replay or replay-result")
	}
	switch args[0] {
	case "help", "-h", "--help":
		c.out("%s\n", commandHelp["dot"])
		return nil
	case "memory":
		if len(args) != 2 && len(args) != 3 {
			return usageErr("dot memory audit | apply | apply-sources | restore BATCH | stats")
		}
		mode := args[1]
		b := map[string]string{"mode": mode}
		if mode == "restore" && len(args) == 3 && args[2] != "" {
			b["batch"] = args[2]
		} else if len(args) != 2 || (mode != "audit" && mode != "apply" && mode != "apply-sources" && mode != "stats") {
			return usageErr("dot memory audit | apply | apply-sources | restore BATCH | stats")
		}
		raw, err := c.request(http.MethodPost, "/api/cli/dot/memory", nil, b)
		if err != nil {
			return err
		}
		c.printRaw(raw)
		return nil
	case "chat-search", "search":
		return c.dotSearch(args[0], args[1:])
	case "watch":
		return c.dotWatch(args[1:])
	case "card":
		return c.dotCard(args[1:])
	case "rule", "rules":
		return c.dotRule(args[1:])
	case "bus":
		return c.dotBus(args[1:])
	case "replay", "replay-result":
		return c.dotReplay(args[0], args[1:])
	case "report":
		return c.dotReport(args[1:])
	case "filter":
		return c.dotFilter(args[1:])
	case "filter-report":
		return c.dotFilterReport(args[1:])
	case "cost":
		return c.dotCost(args[1:])
	case "case", "cases":
		return c.dotCase(args[1:])
	case "feedback":
		return c.dotFeedback(args[1:])
	case "questions", "question":
		return c.dotQuestions(args[1:])
	}
	return usageErr("unknown dot command %q", args[0])
}

// Only fixed read operations are exposed to background workers. Never forward a raw graph action.
func (c *cli) bindRead(body map[string]any, query, about, scope string, needs []string) {
	if run, token, _, _, err := c.dotRun(); err == nil {
		body["runId"] = run
		body["proof"] = hubproto.GraphSearchProof(fmt.Sprintf("%x", sha256.Sum256([]byte(token))), run, query, about, scope, needs)
	}
}

func (c *cli) dotSearch(op string, args []string) error {
	flags := map[string]string{"scope": "scope"}
	if op == "search" {
		flags["about"] = "about"
		flags["need"] = "need"
	}
	f, err := parseFlags(args, flags)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(strings.Join(f.pos, " "))
	if query == "" {
		return usageErr("harnessly dot %s QUERY", op)
	}
	scope := f.values["scope"]
	path := "/api/cli/chat/search"
	body := map[string]any{"query": query}
	if op == "chat-search" {
		if scope == "" {
			scope = "mine"
		}
		if scope != "mine" && scope != "team" && scope != "all" {
			return usageErr("scope: mine, team or all")
		}
	} else {
		path = "/api/cli/dot/graph"
		if scope == "" {
			scope = "auto"
		}
		if scope != "known" && scope != "auto" && scope != "wide" {
			return usageErr("scope: known, auto or wide")
		}
		body["action"] = "search"
		body["about"] = f.values["about"]
		var needs []string
		if need := strings.TrimSpace(f.values["need"]); need != "" {
			needs = []string{need}
			body["need"] = needs
		}
		c.bindRead(body, query, f.values["about"], scope, needs)
	}
	if op == "chat-search" {
		c.bindRead(body, query, "history", scope, []string{"chat_search"})
	}
	body["scope"] = scope
	raw, err := c.request(http.MethodPost, path, nil, body)
	if err != nil {
		return err
	}
	c.printRaw(raw)
	return nil
}

func (c *cli) dotReplay(op string, args []string) error {
	f, err := parseFlags(args, map[string]string{"from": "from", "to": "to", "ref": "ref", "sources": "sources", "set": "set", "against": "against", "check": "check", "model": "model"})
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
			return usageErr("harnessly dot replay --from RFC3339 --to RFC3339 [--ref VERSION] [--sources A,B] [--set synthetic:day-v1|synthetic:real-v1] [--model haiku|sonnet]")
		}
		var sources []string
		for _, source := range strings.Split(f.values["sources"], ",") {
			if source = strings.TrimSpace(source); source != "" {
				sources = append(sources, source)
			}
		}
		body = map[string]any{"from": f.values["from"], "to": f.values["to"], "ref": f.values["ref"], "set": f.values["set"], "sources": sources, "model": f.values["model"]}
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
		if output.Replay.Status != "done" || !strings.HasPrefix(output.Replay.Dataset, "synthetic:") || output.Stats["unverified"] > 0 || output.Stats["regressions"] > 0 || output.Stats["noData"] > 0 || output.Stats["done"] == 0 {
			return fail("synthetic replay is incomplete or differs from the expected results")
		}
	}
	return nil
}

// dotReportDoc is the document a report brings: what the run prepared for the person (--doc-title with --doc-md or
// --doc-html).
type dotReportDoc struct{ title, content, format string }

// readDotDocument reads the document of a report and what is wrong with its flags; an empty content is no document.
func readDotDocument(v map[string]string, runID string) (doc dotReportDoc, problems []string) {
	doc = dotReportDoc{title: strings.TrimSpace(v["doc-title"]), content: v["doc-md"], format: "md"}
	bad := func(field, want, example string) {
		problems = append(problems, dotreport.Problem(field, want, example))
	}
	html := v["doc-html"]
	switch {
	case strings.TrimSpace(html) != "" && strings.TrimSpace(doc.content) != "":
		bad("--doc-md, --doc-html", "только одно из двух", "--doc-title 'Итоги встречи' --doc-md '# Итоги'")
	case strings.TrimSpace(html) != "":
		doc.content, doc.format = html, "html"
	}
	if strings.TrimSpace(doc.content) == "" {
		if doc.title != "" {
			bad("--doc-title", "вместе с самим документом: --doc-md или --doc-html", "--doc-title 'Итоги встречи' --doc-md '# Итоги'")
		}
		return dotReportDoc{}, problems
	}
	if doc.title == "" {
		bad("--doc-title", "название документа", "--doc-title 'Итоги встречи'")
	}
	if v["result"] != "" {
		bad("--result", "без него: документ и есть карточка отчёта", "--doc-title 'Итоги встречи' --doc-md '# Итоги'")
	}
	if strings.EqualFold(strings.TrimSpace(v["outcome"]), "quiet") {
		bad("--outcome", "не quiet: тихий отчёт документа не несёт", "убери --outcome quiet или --doc-*")
	}
	if strings.HasPrefix(runID, hubproto.DotReplayRunPrefix) {
		bad("--doc-title", "не в прогоне дня: он документов не делает", "убери --doc-*")
	}
	return doc, problems
}

// publishDotDocument publishes a report's document as one only the person sees, and returns its card. It is the one thing
// a read-only run may make: the text comes in the report's own arguments, so the run needs no right to write files or
// run anything else.
func (c *cli) publishDotDocument(doc dotReportDoc) (map[string]any, error) {
	out, _, err := c.sendDoc(map[string]any{"title": doc.title, "format": doc.format, "content": doc.content, "visibility": "private"})
	if err != nil {
		return nil, err
	}
	address := c.docAddress(out)
	if address == "" {
		return nil, fail("the document %s is published, but this machine does not know its address: send the report without --doc-*", out.Slug)
	}
	return map[string]any{"kind": "doc", "title": doc.title, "url": address}, nil
}

func (c *cli) dotReport(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		c.out("%s\n", commandHelp["dot"])
		return nil
	}
	f, err := parseFlags(args, map[string]string{
		"summary":            "summary",
		"action":             "action",
		"source":             "source",
		"source-name":        "source-name",
		"source-at":          "source-at",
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
		"doc-title":          "doc-title",
		"doc-md":             "doc-md",
		"doc-html":           "doc-html",
		"result":             "result",
		"state":              "state",
		"watch-plan":         "watch-plan",
		"watch-done":         "watch-done",
		"rule-preset":        "rule-preset",
		"rule-title":         "rule-title",
		"rule-instruction":   "rule-instruction",
		"rule-scope":         "rule-scope",
		"rule-delete":        "rule-delete",
		"draft":              "draft",
		"draft-title":        "draft-title",
		"draft-target":       "draft-target",
		"area":               "area",
		"importance":         "importance",
		"why":                "why",
		"layers":             "layers",
		"ask":                "ask",
		"answers":            "answers",
	})
	if err != nil {
		return err
	}
	if len(f.pos) > 0 {
		return usageErr("dot report takes no words besides its options: --summary TEXT [--outcome quiet|urgent] [--body TEXT] [--watch-title TEXT --watch-wake TIME] [--watch-done ID] [--draft TEXT]")
	}
	// What is wrong with the flags is told in one answer: each refusal costs the run a turn.
	var form []string
	bad := func(field, want, example string) { form = append(form, dotreport.Problem(field, want, example)) }
	outcome := strings.ToLower(strings.TrimSpace(f.values["outcome"]))
	switch outcome {
	case "", "quiet", "urgent", "start_task", "thread_summary":
	default:
		bad("--outcome", "quiet, urgent, start_task или thread_summary; обычный пункт — без флага", "--outcome quiet")
		outcome = ""
	}
	summary := strings.TrimSpace(f.values["summary"])
	runID, token, port, checked, err := c.dotRun()
	if err != nil {
		return err
	}
	if !checked && summary == "" && outcome != "quiet" {
		bad("--summary", "одна строка о том, что нашёл запуск", "--summary 'Олег ждёт итог по рассылке'")
	}
	var artifacts []map[string]any
	if checked || f.values["action"] != "" || f.values["source"] != "" || f.values["source-name"] != "" || f.values["source-at"] != "" {
		artifacts = append(artifacts, map[string]any{"kind": dotreport.MetadataKind,
			"action": f.values["action"], "source": f.values["source"], "sourceName": f.values["source-name"], "at": f.values["source-at"]})
	}
	if area := strings.ToLower(strings.TrimSpace(f.values["area"])); area != "" {
		if !checked && area != "work" && area != "life" {
			bad("--area", "work или life", "--area work")
		}
		artifacts = append(artifacts, map[string]any{"kind": "area", "value": area})
	}
	if checked {
		// The hub asks the sorting for its layers only from a CLI that can pass them.
		artifacts = append(artifacts, map[string]any{"kind": dotreport.CapsKind, "layers": true})
	}
	if raw := strings.TrimSpace(f.values["layers"]); raw != "" {
		var layers map[string]any
		if len(raw) > 16<<10 || json.Unmarshal([]byte(raw), &layers) != nil || layers == nil {
			bad("--layers", "JSON-объект до 16 КиБ", `--layers '{"signals":[],"context":"","action":[],"temporal":[],"knowledge":[],"state":[],"attention":{"importance":3,"confidence":0.9,"novelty":0.5,"relevance":0.5}}'`)
		} else {
			artifacts = append(artifacts, map[string]any{"kind": dotreport.LayersKind, "layers": layers})
		}
	}
	if raw := strings.TrimSpace(f.values["ask"]); raw != "" {
		// A question to the person: one object or a list; the hub queues and merges them.
		var one map[string]any
		var many []map[string]any
		switch {
		case len(raw) <= 8<<10 && json.Unmarshal([]byte(raw), &one) == nil && one != nil:
			many = []map[string]any{one}
		case len(raw) <= 8<<10 && json.Unmarshal([]byte(raw), &many) == nil:
		default:
			many = nil
			bad("--ask", "JSON-объект вопроса или список таких, до 8 КиБ", `--ask '{"text":"Кто такой Жорен?","subject":"Жорен","case":"dw_…","why":"чтобы понимать его сообщения","default":"организатор","tried":["чат, 60 сообщений"],"urgent":false}'`)
		}
		for _, q := range many {
			artifacts = append(artifacts, map[string]any{"kind": dotreport.QuestionKind, "question": q})
		}
	}
	if raw := strings.TrimSpace(f.values["answers"]); raw != "" {
		var answers map[string]any
		if len(raw) > 8<<10 || json.Unmarshal([]byte(raw), &answers) != nil || answers == nil {
			bad("--answers", "JSON-объект «id вопроса — ответ», до 8 КиБ", `--answers '{"q_1":"да, это организатор"}'`)
		} else {
			artifacts = append(artifacts, map[string]any{"kind": dotreport.AnswersKind, "answers": answers})
		}
	}
	if raw := strings.TrimSpace(f.values["importance"]); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 5 {
			bad("--importance", "целое число от 1 до 5", "--importance 3 --why 'сегодня срок'")
		} else {
			artifacts = append(artifacts, map[string]any{"kind": "importance", "value": n, "why": strings.TrimSpace(f.values["why"])})
		}
	}
	// What a report makes (its document, its widget) is made after its flags are known to be right.
	var effects []func() error
	doc, docProblems := readDotDocument(f.values, runID)
	form = append(form, docProblems...)
	if doc.content != "" && len(docProblems) == 0 {
		card := map[string]any{"kind": "dot_result"}
		artifacts = append(artifacts, card)
		effects = append(effects, func() error {
			made, err := c.publishDotDocument(doc)
			card["result"] = made
			return err
		})
	}
	if raw := f.values["result"]; raw != "" {
		if !checked && outcome == "quiet" {
			bad("--result", "не вместе с --outcome quiet: тихий отчёт карточки не несёт", "убери --result или --outcome quiet")
		}
		var result map[string]any
		switch {
		case len(raw) > widgetcatalog.MaxTreeBytes || json.Unmarshal([]byte(raw), &result) != nil ||
			(result["kind"] == nil && !widgetcatalog.IsWidget(result)):
			if !checked {
				bad("--result", "дерево виджета, блок каталога или объект с kind, JSON до 32 КиБ", `--result '{"type":"alert","version":1,"props":{"title":"Диск базы почти полон"}}'`)
			}
			artifacts = append(artifacts, map[string]any{"kind": "dot_invalid_result"})
		default:
			if !checked {
				var findings []widgetcatalog.Error
				if widgetcatalog.IsTree(result) {
					findings = widgetcatalog.CheckTree(result)
				} else if widgetcatalog.Envelope(result) {
					findings = widgetcatalog.Check(result)
				}
				if len(findings) > 0 {
					bad("--result", "виджет, который проходит harnessly widget check; исправь:\n"+widgetcatalog.Format(findings), "harnessly widget show alert")
				}
			}
			if !checked && result["kind"] == "widget" {
				effects = append(effects, func() error { return c.saveDotWidget(result, runID) })
			}
			artifacts = append(artifacts, map[string]any{"kind": "dot_result", "result": result})
		}
	}
	if raw := f.values["watch-plan"]; raw != "" {
		var plan map[string]any
		if len(raw) > 64<<10 || json.Unmarshal([]byte(raw), &plan) != nil || plan == nil {
			bad("--watch-plan", "JSON-объект до 64 КиБ, как его печатает harnessly dot watch", `--watch-plan '{"connections":["c-…"],"code":"…"}'`)
		} else {
			artifacts = append(artifacts, map[string]any{"kind": "watch_plan", "plan": plan})
		}
	}
	if strings.TrimSpace(f.values["rule-preset"]) != "" || strings.TrimSpace(f.values["rule-instruction"]) != "" {
		artifacts = append(artifacts, map[string]any{
			"kind":        "rule_upsert",
			"presetKey":   strings.TrimSpace(f.values["rule-preset"]),
			"title":       strings.TrimSpace(f.values["rule-title"]),
			"instruction": strings.TrimSpace(f.values["rule-instruction"]),
			"scope":       strings.TrimSpace(f.values["rule-scope"]),
		})
	}
	if del := strings.TrimSpace(f.values["rule-delete"]); del != "" {
		artifacts = append(artifacts, map[string]any{"kind": "rule_delete", "id": del})
	}
	if doc := strings.TrimSpace(f.values["doc"]); doc != "" {
		if !checked && !strings.HasPrefix(doc, "https://") {
			bad("--doc", "HTTPS-ссылка на документ", "--doc https://docs.example.com/a/itogi")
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

	if len(form) > 0 && !checked {
		return usageErr("%s", dotreport.Refusal(form))
	}
	for _, f := range effects {
		if err := f(); err != nil {
			return err
		}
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
	if len(form) > 0 {
		// The machine's agent adds them to what it finds itself, and forgives them on the last try.
		payload["formProblems"] = form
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
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 256<<10)) // every problem of a report, whole
	if res.StatusCode == http.StatusUnprocessableEntity {
		var rejected struct {
			Problems  []string `json:"problems"`
			Remaining int      `json:"remaining"`
		}
		if json.Unmarshal(answer, &rejected) == nil && len(rejected.Problems) > 0 {
			return fail("%s\nОсталось исправлений: %d", dotreport.Refusal(rejected.Problems), rejected.Remaining)
		}
	}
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

// dotFilter is the cheap filter of Metis on this machine: the hub runs it here before the full sorting of an
// event, with the request in HARNESS_ROUTINE_STATE (or stdin), and reads p from what it prints. --text-file judges a
// text given whole (an eval), by the same path.
func (c *cli) dotFilter(args []string) error {
	f, err := parseFlags(args, map[string]string{"text-file": "text-file", "model": "model", "think": "think", "about-file": "about-file", "question": "question"})
	if err != nil {
		return err
	}
	var req dotsignal.Request
	if path := f.values["text-file"]; path != "" {
		text, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		req.Context, req.Event = string(text), json.RawMessage(`{}`)
	} else {
		raw := strings.TrimSpace(c.env.Getenv("HARNESS_ROUTINE_STATE"))
		if raw == "" {
			b, err := io.ReadAll(io.LimitReader(c.env.Stdin, 256<<10))
			if err != nil {
				return err
			}
			raw = strings.TrimSpace(string(b))
		}
		if json.Unmarshal([]byte(raw), &req) != nil {
			return usageErr("harnessly dot filter: a request {model, think, about, event} in HARNESS_ROUTINE_STATE or stdin, or --text-file FILE")
		}
	}
	if m := f.values["model"]; m != "" {
		req.Model = m
	}
	if q := f.values["question"]; q != "" {
		req.Question = q
	}
	if t := f.values["think"]; t != "" {
		req.Think = t == "true" || t == "on" || t == "1"
	}
	if path := f.values["about-file"]; path != "" {
		about, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		req.About = string(about)
	}
	if req.Model != "" && !dotsignal.AllowedModel(req.Model) {
		return usageErr("--model: one of the cheap models: %s", strings.Join(dotsignal.Models(), ", "))
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/filter", nil, req)
	if err != nil {
		return err
	}
	c.printRaw(raw)
	return nil
}

// dotFilterReport shows the A/B of the cheap filter by arm, and sets its threshold or its model for chats.
func (c *cli) dotFilterReport(args []string) error {
	f, err := parseFlags(args, map[string]string{"days": "days", "threshold": "threshold", "chat-model": "chat-model"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	if v := f.values["days"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			return usageErr("--days takes 1 to 90")
		}
		body["days"] = n
	}
	if v := f.values["threshold"]; v != "" {
		x, err := strconv.ParseFloat(v, 64)
		if err != nil || x <= 0 || x >= 1 {
			return usageErr("--threshold takes a p between 0 and 1, e.g. 0.3")
		}
		body["threshold"] = x
	}
	if v := f.values["chat-model"]; v != "" {
		if !dotsignal.AllowedModel(v) {
			return usageErr("--chat-model: one of %s", strings.Join(dotsignal.Models(), ", "))
		}
		body["chatModel"] = v
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/filter-report", nil, body)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var r struct {
		Config struct {
			Threshold float64 `json:"threshold"`
			ChatModel string  `json:"chatModel"`
		} `json:"config"`
		WorkerRules *hubproto.DotWorkerRules `json:"workerRules"`
		Days        int                      `json:"days"`
		Arms        []struct {
			Arm, Model                    string
			Events, Passed, Failed, Cards int
			Dislikes                      *int
			CostUSD                       float64 `json:"costUsd"`
			MedianMs                      int64   `json:"medianMs"`
			Via                           []string
		} `json:"arms"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	c.out("Фильтр Метиса за %d дн.: порог %.2f, чаты — %s\n", r.Days, r.Config.Threshold, r.Config.ChatModel)
	if rules := r.WorkerRules; rules != nil {
		state := func(enabled bool) string {
			if enabled {
				return "да"
			}
			return "нет"
		}
		c.out("Правила профиля сейчас · работа с кодом — %s · поручения по договорённостям — %s · разбор инцидентов в отдельном чате — %s\n",
			state(rules.CodeWork), state(rules.Promises), state(rules.Incidents))
	}
	c.out("плечо\tмодель\tсобытий\tдальше\tкарточек\tдизлайков\tсбоев\t$\tмедиана\tпуть\n")
	for _, a := range r.Arms {
		dis := "—"
		if a.Dislikes != nil {
			dis = strconv.Itoa(*a.Dislikes)
		}
		c.out("%s\t%s\t%d\t%d\t%d\t%s\t%d\t%.4f\t%dms\t%s\n", a.Arm, a.Model, a.Events, a.Passed, a.Cards, dis, a.Failed, a.CostUSD, a.MedianMs, strings.Join(a.Via, ","))
	}
	return nil
}

// MetisMark ends a text that Metis wrote into a tracker or a wiki in the person's name: the things Metis
// made are marked, so that the events about them are not taken for the person's own news.
const MetisMark = connectors.MetisMark

// viaMetis marks a text written inside a run of Metis; outside a run the text stays as it is.
func (c *cli) viaMetis(text string) string {
	if strings.TrimSpace(text) == "" || strings.Contains(text, MetisMark) {
		return text
	}
	environ := c.env.Environ
	if environ == nil {
		environ = os.Environ
	}
	for _, kv := range environ() {
		if k, v, _ := strings.Cut(kv, "="); strings.HasSuffix(k, dotRunSuffix) && v != "" {
			return strings.TrimRight(text, "\n") + "\n\n" + MetisMark
		}
	}
	return text
}

// dotCost shows what Metis spent by day and stage, the funnel of events and the filter's arms in money.
func (c *cli) dotCost(args []string) error {
	f, err := parseFlags(args, map[string]string{"days": "days", "from": "from", "to": "to", "zone": "zone"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	if v := f.values["days"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			return usageErr("--days takes 1 to 90")
		}
		body["days"] = n
	}
	for _, k := range []string{"from", "to", "zone"} {
		if v := f.values[k]; v != "" {
			body[k] = v
		}
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/cost", nil, body)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var r struct {
		From, To, Zone string
		CostUSD        float64 `json:"costUsd"`
		Days           []struct {
			Day      string
			CostUSD  float64 `json:"costUsd"`
			UsageUSD float64 `json:"usageUsd"`
			Sessions int
			Stages   []struct {
				Stage               string
				Calls, Unpriced     int
				TokensIn, TokensOut int64
				CostUSD             float64 `json:"costUsd"`
			}
			Arms []struct {
				Arm, Model                string
				Events, Passed, Cards     int
				CostUSD, SortUSD, WorkUSD float64
				Feedback                  map[string]int
			}
			Funnel                 struct{ Events, Addressed, Filtered, Skipped, Sorted, Cards, Work, Probes, ProbeCards int }
			MarkedImportant        int      `json:"markedImportant"`
			CostPerMarkedImportant *float64 `json:"costPerMarkedImportantCard"`
		}
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	c.out("Метис %s — %s (%s): $%.4f\n", r.From, r.To, r.Zone, r.CostUSD)
	for _, d := range r.Days {
		c.out("\n%s  $%.4f  (usage_calls тех же сессий: $%.4f, сессий %d)\n", d.Day, d.CostUSD, d.UsageUSD, d.Sessions)
		f := d.Funnel
		c.out("  воронка: событий %d → по правилам %d, фильтр отсёк %d, иначе пропущено %d, разобрано %d, карточек %d, работа %d\n",
			f.Events, f.Addressed, f.Filtered, f.Skipped, f.Sorted, f.Cards, f.Work)
		if f.Probes > 0 {
			c.out("  фоновых проверок %d, из них с карточкой %d. Эти карточки уже входят в итог дня.\n", f.Probes, f.ProbeCards)
		}
		if d.CostPerMarkedImportant != nil && d.MarkedImportant > 0 {
			c.out("  отметок «Важно» %d, расходы дня на одну такую отметку $%.4f\n", d.MarkedImportant, *d.CostPerMarkedImportant)
		} else if f.Cards > 0 {
			c.out("  нет данных о карточках с отметкой «Важно». Отсутствие дизлайка не подтверждает пользу.\n")
		}
		c.out("  этап\tвызовов\tтокены вх/вых\t$\tбез цены\n")
		for _, s := range d.Stages {
			c.out("  %s\t%d\t%d/%d\t%.4f\t%d\n", s.Stage, s.Calls, s.TokensIn, s.TokensOut, s.CostUSD, s.Unpriced)
		}
		if len(d.Arms) > 0 {
			c.out("  плечо\tмодель\tсобытий\tдальше\tкарточек\t$ фильтр\t$ разбор\t$ работа\tотметки\n")
			for _, a := range d.Arms {
				var marks []string
				for k, n := range a.Feedback {
					marks = append(marks, fmt.Sprintf("%s:%d", k, n))
				}
				sort.Strings(marks)
				c.out("  %s\t%s\t%d\t%d\t%d\t%.4f\t%.4f\t%.4f\t%s\n", a.Arm, a.Model, a.Events, a.Passed, a.Cards, a.CostUSD, a.SortUSD, a.WorkUSD, strings.Join(marks, " "))
			}
		}
	}
	return nil
}

// dotCase reads and changes the cases of Metis through the hub, as the person of this machine.
func (c *cli) dotCase(args []string) error {
	if len(args) == 0 {
		args = []string{"focus"}
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		c.out("%s\n", commandHelp["dot"])
		return nil
	}
	rest := append([]string(nil), args[1:]...)
	for i, a := range rest {
		if a == "--all" {
			rest[i] = "--all=1"
		}
	}
	f, err := parseFlags(rest, map[string]string{"kind": "kind", "label": "label", "when": "when", "end": "end", "rrule": "rrule",
		"wait": "wait", "duration": "duration", "anchor": "anchor", "offset": "offset", "from": "from", "thread": "thread", "dir": "dir",
		"key": "key", "why": "why", "subject": "subject", "status": "status", "name": "name", "role": "role", "resolution": "resolution",
		"if-match": "if-match", "keep": "keep", "tz": "tz", "precision": "precision", "all": "all"})
	if err != nil {
		return err
	}
	v := f.values
	pos := f.pos
	need := func(n int, usage string) error {
		if len(pos) < n {
			return usageErr("harnessly dot case %s %s", args[0], usage)
		}
		return nil
	}
	call := map[string]any{"action": args[0], "why": v["why"]}
	if len(pos) > 0 {
		call["id"] = pos[0]
	}
	switch args[0] {
	case "list":
		call["all"] = v["all"] != "" && v["all"] != "false"
	case "focus", "questions", "missed":
	case "get":
		if err := need(1, "ID"); err != nil {
			return err
		}
	case "mark":
		if err := need(1, "ID --kind K --label TEXT [--when WHEN]"); err != nil {
			return err
		}
		m := map[string]any{"kind": v["kind"], "label": v["label"], "when": v["when"], "endWhen": v["end"], "rrule": v["rrule"],
			"wait": v["wait"], "duration": v["duration"], "anchorMark": v["anchor"], "offset": v["offset"], "awaitFrom": v["from"],
			"awaitThread": v["thread"], "awaitDir": v["dir"], "key": v["key"], "tz": v["tz"], "precision": v["precision"], "why": v["why"]}
		call["mark"] = m
	case "mark-status":
		if err := need(3, "ID MARK done|cancelled"); err != nil {
			return err
		}
		call["markId"], call["status"] = pos[1], pos[2]
	case "fact":
		if err := need(2, "ID TEXT"); err != nil {
			return err
		}
		call["fact"] = map[string]any{"text": strings.Join(pos[1:], " "), "subject": v["subject"], "status": v["status"], "why": v["why"]}
	case "key":
		if err := need(3, "ID KIND VALUE"); err != nil {
			return err
		}
		call["action"], call["keys"] = "keys", []map[string]string{{"kind": pos[1], "value": pos[2]}}
	case "member":
		if err := need(2, "ID REF"); err != nil {
			return err
		}
		call["member"] = map[string]any{"personRef": pos[1], "name": v["name"], "role": v["role"]}
	case "phase":
		if err := need(2, "ID PHASE"); err != nil {
			return err
		}
		call["phase"], call["text"] = pos[1], v["resolution"]
		if m := v["if-match"]; m != "" {
			n, err := strconv.ParseInt(m, 10, 64)
			if err != nil {
				return usageErr("--if-match takes the case's version")
			}
			call["ifMatch"] = n
		}
	case "attention":
		if err := need(2, "ID answered|irrelevant"); err != nil {
			return err
		}
		call["text"] = pos[1]
	case "merge":
		if err := need(2, "ID INTO"); err != nil {
			return err
		}
		call["into"] = pos[1]
	case "undo":
		if err := need(2, "ID ENTRY"); err != nil {
			return err
		}
		call["entry"] = pos[1]
	case "unlink":
		if err := need(2, "ID EVENT"); err != nil {
			return err
		}
		call["event"] = pos[1]
	case "answer":
		if err := need(1, "ID [--keep FACT] [TEXT]"); err != nil {
			return err
		}
		call["keep"], call["text"] = v["keep"], strings.Join(pos[1:], " ")
	default:
		return usageErr("unknown dot case command %q", args[0])
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/case", nil, call)
	if err != nil {
		return err
	}
	c.printRaw(raw)
	return nil
}

// dotFeedback shows the person's marks on Metis's cards — by reason, the filter's calibration by arm, the misses —
// or puts a mark on a card.
func (c *cli) dotFeedback(args []string) error {
	f, err := parseFlags(args, map[string]string{"days": "days", "message": "message", "reason": "reason", "note": "note"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	if v := f.values["days"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			return usageErr("--days takes 1 to 90")
		}
		body["days"] = n
	}
	for _, k := range []string{"message", "reason", "note"} {
		if v := f.values[k]; v != "" {
			body[k] = v
		}
	}
	if body["reason"] != nil && body["message"] == nil {
		return usageErr("--reason needs --message ID")
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/feedback", nil, body)
	if err != nil {
		return err
	}
	if c.json || body["message"] != nil {
		c.printRaw(raw)
		return nil
	}
	var r struct {
		Days     int
		ByReason map[string]int `json:"byReason"`
		Arms     []struct {
			Arm                                                          string
			Labelled, Needed, NotNeeded, LostAtThreshold, CutAtThreshold int
			CutAtSuggested                                               int
			Threshold, Suggested, Brier                                  float64
			Note                                                         string
		}
		Missed []struct {
			MessageID, Reason, Source, Thread string
			Importance                        int
		}
		Rules []string
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	var reasons []string
	for k, n := range r.ByReason {
		reasons = append(reasons, fmt.Sprintf("%s:%d", k, n))
	}
	sort.Strings(reasons)
	c.out("Отметки за %d дн.: %s\n", r.Days, strings.Join(reasons, " "))
	c.out("плечо\tразмечено\tнужных\tненужных\tпорог\tпотеряно\tотсечено\tпредложено\tотсечёт\tBrier\n")
	for _, a := range r.Arms {
		c.out("%s\t%d\t%d\t%d\t%.2f\t%d\t%d\t%.2f\t%d\t%.3f\t%s\n", a.Arm, a.Labelled, a.Needed, a.NotNeeded, a.Threshold,
			a.LostAtThreshold, a.CutAtThreshold, a.Suggested, a.CutAtSuggested, a.Brier, a.Note)
	}
	if len(r.Missed) > 0 {
		c.out("Пропуски (нужное, показанное тихо или поздно): %d\n", len(r.Missed))
		for _, m := range r.Missed {
			c.out("  %s\t%s\tважность %d\t%s\n", m.MessageID, m.Reason, m.Importance, firstNonEmpty(m.Thread, m.Source))
		}
	}
	for _, t := range r.Rules {
		c.out("правило: %s\n", t)
	}
	return nil
}

// dotQuestions shows the shared queue of Metis's questions to the person or answers one.
func (c *cli) dotQuestions(args []string) error {
	body := map[string]any{"action": "list"}
	switch {
	case len(args) > 0 && args[0] == "answer":
		if len(args) < 3 {
			return usageErr("harnessly dot questions answer ID TEXT")
		}
		body = map[string]any{"action": "answer", "id": args[1], "text": strings.Join(args[2:], " ")}
	case len(args) > 0 && args[0] == "--all":
		body["all"] = true
	case len(args) > 0:
		return usageErr("harnessly dot questions [--all] | answer ID TEXT")
	}
	raw, err := c.request(http.MethodPost, "/api/cli/dot/questions", nil, body)
	if err != nil {
		return err
	}
	c.printRaw(raw)
	return nil
}
