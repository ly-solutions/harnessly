package hlcli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/watchspec"
)

// Watchers on the bus: harnessly dot watch create|check|test|list|show|update|stop|history|recipes,
// harnessly dot card list|show|set|reference, harnessly dot bus events|event|triggers|mode|subscriptions.
// Every command is one operation of the hub (dot.WatcherOps) through /api/cli/dot/watchers; check and test run here too
// without a runtime. A refusal by the hub must reach the caller unchanged.

// watchSubcommands are the subcommands of harnessly dot watch; anything else is the old phrase form.
var watchSubcommands = map[string]string{
	"create": "watcher.create", "check": "watcher.check", "test": "watcher.test", "list": "watcher.list",
	"show": "watcher.get", "update": "watcher.update", "stop": "watcher.stop", "history": "watcher.history",
	"recipes": "watcher.recipes",
}

// boolFlags take no value: "--poll" is "--poll=true".
var watchBoolFlags = map[string]bool{"poll": true, "no-model": true, "all": true, "local": true}

func boolArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		name := strings.TrimLeft(a, "-")
		if strings.HasPrefix(a, "--") && watchBoolFlags[name] {
			a = "--" + name + "=true"
		}
		out = append(out, a)
	}
	return out
}

// A transport failure is the only reason to fall back to a local simulation.
// A 502 can carry a refusal by the hub (such as an unknown connection).
type watchOffline struct{ error }

func (c *cli) watchOp(op string, body map[string]any) (json.RawMessage, error) {
	body["op"] = op
	status, raw, err := c.call(http.MethodPost, "/api/cli/dot/watchers", nil, body)
	if err != nil {
		if op == "watcher.check" || op == "watcher.test" {
			return nil, watchOffline{err}
		}
		return nil, err
	}
	if status < 200 || status > 299 {
		return nil, apiError(status, raw)
	}
	var out struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(raw, &out) != nil || out.Result == nil {
		if op == "watcher.check" || op == "watcher.test" {
			return nil, fail("the hub returned no watcher result")
		}
		return raw, nil
	}
	return out.Result, nil
}

func (c *cli) readSpecFile(path string) (watchspec.Spec, error) {
	var spec watchspec.Spec
	raw, err := c.readArgFile(path)
	if err != nil {
		return spec, err
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return spec, usageErr("--spec %s: not a watcher spec: %v", path, err)
	}
	return spec, nil
}

func (c *cli) readArgFile(path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(io.LimitReader(c.env.Stdin, 256<<10))
	}
	return os.ReadFile(path)
}

func (c *cli) printJSON(raw []byte) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		c.printRaw(raw)
		return
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	c.out("%s\n", b)
}

// chatTab is the tab of the chat the command runs in, for a watcher to come back to; "" outside one.
func (c *cli) chatTab() string {
	if t := strings.TrimSpace(c.env.Getenv("HARNESSLY_TAB_ID")); t != "" {
		return t
	}
	session := c.session()
	if session == "" {
		return ""
	}
	tabs, err := c.listTabs(c.workspace)
	if err != nil {
		return ""
	}
	for _, tab := range tabs {
		if tab.SessionName == session && tab.TabID != "" {
			return tab.TabID
		}
	}
	return ""
}

func (c *cli) dotWatch(args []string) error {
	if len(args) == 0 {
		return usageErr("harnessly dot watch create|check|test|list|show|update|stop|history|recipes, or harnessly dot watch PHRASE")
	}
	if args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		c.out("%s\n", commandHelp["dot"])
		return nil
	}
	op, ok := watchSubcommands[args[0]]
	if !ok {
		return c.dotWatchPhrase(args)
	}
	f, err := parseFlags(boolArgs(args[1:]), map[string]string{"spec": "spec", "parent": "parent", "chat": "chat", "event-file": "event-file",
		"content": "content", "seq": "seq", "recent": "recent", "poll": "poll", "state": "state", "no-model": "no-model", "p": "p",
		"all": "all", "limit": "limit", "local": "local"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	id := ""
	if len(f.pos) > 0 {
		id = f.pos[0]
		body["id"] = id
	}
	needID := func() error {
		if id == "" {
			return usageErr("harnessly dot watch %s ID", args[0])
		}
		return nil
	}
	var spec *watchspec.Spec
	if path := f.values["spec"]; path != "" {
		s, err := c.readSpecFile(path)
		if err != nil {
			return err
		}
		spec = &s
		body["spec"] = s
	}
	switch args[0] {
	case "create", "check", "test", "update":
		if spec == nil {
			return usageErr("harnessly dot watch %s --spec FILE (JSON of the watcher; - reads stdin)", args[0])
		}
		// Checked here first: a refusal names the field before anything goes to the hub.
		if _, err := watchspec.Compile(*spec, time.Now()); err != nil {
			return fail("%v", err)
		}
	}
	switch args[0] {
	case "show", "update", "stop":
		if err := needID(); err != nil {
			return err
		}
	case "create":
		if p := f.values["parent"]; p != "" {
			body["parentId"] = p
		}
		chat := f.values["chat"]
		if chat == "" {
			chat = c.chatTab()
		}
		if chat != "" {
			body["chat"] = chat
		}
	case "list":
		body["all"] = f.values["all"] == "true"
	case "history":
		if err := needID(); err != nil {
			return err
		}
		if n, err := strconv.Atoi(f.values["limit"]); err == nil {
			body["limit"] = n
		}
	case "recipes":
		if id != "" {
			r, ok := watchspec.RecipeByID(id)
			if !ok {
				return usageErr("no recipe %q; harnessly dot watch recipes lists them", id)
			}
			b, _ := json.MarshalIndent(r, "", "  ")
			c.out("%s\n", b)
			return nil
		}
		for _, r := range watchspec.Recipes {
			c.out("%-22s %s\n", r.ID, r.Ask)
		}
		c.out("\nharnessly dot watch recipes ID prints a recipe's spec and why it is made so.\n")
		return nil
	case "check":
		if f.values["local"] == "true" {
			return c.checkWatchLocally(*spec)
		}
	case "test":
		if path := f.values["event-file"]; path != "" {
			raw, err := c.readArgFile(path)
			if err != nil {
				return err
			}
			if !json.Valid(raw) {
				return usageErr("--event-file: JSON of a bus event")
			}
			body["event"] = json.RawMessage(raw)
		}
		if v := f.values["content"]; v != "" {
			body["content"] = v
		}
		if n, err := strconv.ParseInt(f.values["seq"], 10, 64); err == nil {
			body["seq"] = n
		}
		if n, err := strconv.Atoi(f.values["recent"]); err == nil {
			body["recent"] = n
		}
		body["poll"] = f.values["poll"] == "true"
		body["noModel"] = f.values["no-model"] == "true"
		if p, err := strconv.ParseFloat(f.values["p"], 64); err == nil {
			body["p"] = p
		}
		if st := f.values["state"]; st != "" {
			var m map[string]any
			if json.Unmarshal([]byte(st), &m) != nil {
				return usageErr("--state: a JSON object")
			}
			body["state"] = m
		}
		if f.values["local"] == "true" {
			return c.testWatchLocally(*spec, body)
		}
	}
	raw, err := c.watchOp(op, body)
	if err != nil {
		if _, offline := err.(watchOffline); offline && spec != nil && !c.json {
			if args[0] == "check" {
				return c.checkWatchLocally(*spec)
			}
			c.out("Нет связи с машиной (%v). Локальная симуляция без подключений.\n", err)
			return c.testWatchLocally(*spec, body)
		}
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	switch args[0] {
	case "create", "update":
		var w struct {
			ID, Title, Summary string
		}
		_ = json.Unmarshal(raw, &w)
		verb := "Наблюдатель включён"
		if args[0] == "update" {
			verb = "Наблюдатель обновлён"
		}
		c.out("%s: %s (%s)\n%s\nИстория: harnessly dot watch history %s · остановить: harnessly dot watch stop %s\n", verb, w.Title, w.ID, w.Summary, w.ID, w.ID)
		return nil
	case "stop":
		c.out("Наблюдатель %s остановлен.\n", id)
		return nil
	}
	c.printJSON(raw)
	return nil
}

func (c *cli) checkWatchLocally(spec watchspec.Spec) error {
	cmp, err := watchspec.Compile(spec, time.Now())
	if err != nil {
		return fail("%v", err)
	}
	if c.json {
		b, _ := json.Marshal(map[string]any{"localOnly": true, "syntaxOK": true, "hubChecked": false, "summary": cmp.Summary()})
		c.printRaw(b)
	} else {
		c.out("Локальная проверка синтаксиса прошла. Хаб и доступ к подключениям не проверены. %s\n", cmp.Summary())
	}
	return nil
}

// testWatchLocally runs a spec on this machine: on --event-file or as a poll, without the connections; a model check
// answers --p (1 by default).
func (c *cli) testWatchLocally(spec watchspec.Spec, body map[string]any) error {
	cmp, err := watchspec.Compile(spec, time.Now())
	if err != nil {
		return fail("%v", err)
	}
	in := watchspec.Input{Now: time.Now(), State: spec.State}
	if st, ok := body["state"].(map[string]any); ok {
		in.State = st
	}
	if raw, ok := body["event"].(json.RawMessage); ok {
		var e map[string]any
		if json.Unmarshal(raw, &e) != nil {
			return usageErr("--event-file: JSON of a bus event")
		}
		in.Event = e
	} else if body["poll"] != true {
		return usageErr("locally a test needs --event-file FILE or --poll")
	}
	if s, ok := body["content"].(string); ok {
		in.Content = s
	}
	p := 1.0
	if v, ok := body["p"].(float64); ok {
		p = v
	}
	res := watchspec.Run(context.Background(), cmp, in, watchspec.Deps{
		Call: func(_ context.Context, call watchspec.Call) (any, error) {
			return nil, fmt.Errorf("%s: connections are not reachable in a local test", call.Connection)
		},
		Check: func(context.Context, string, string, string) (float64, error) { return p, nil },
	})
	b, _ := json.MarshalIndent(res, "", "  ")
	c.out("%s\n", b)
	return nil
}

func (c *cli) dotWatchPhrase(args []string) error {
	text := strings.TrimSpace(strings.Join(args, " "))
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
}

func (c *cli) dotCard(args []string) error {
	if len(args) == 0 {
		return usageErr("harnessly dot card list|show CONNECTION|set CONNECTION --card FILE|reference")
	}
	f, err := parseFlags(args[1:], map[string]string{"card": "card"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	if len(f.pos) > 0 {
		body["connection"] = f.pos[0]
	}
	op := ""
	switch args[0] {
	case "list":
		op = "card.list"
	case "show":
		op = "card.get"
	case "set":
		op = "card.set"
		raw, err := c.readArgFile(f.values["card"])
		if err != nil || f.values["card"] == "" {
			return usageErr("harnessly dot card set CONNECTION --card FILE")
		}
		var card map[string]any
		if json.Unmarshal(raw, &card) != nil {
			return usageErr("--card: JSON of a connection card")
		}
		body["card"] = card
	case "reference":
		op = "events.reference"
	default:
		return usageErr("unknown dot card command %q", args[0])
	}
	if (op == "card.get" || op == "card.set") && body["connection"] == nil {
		return usageErr("harnessly dot card %s CONNECTION", args[0])
	}
	raw, err := c.watchOp(op, body)
	if err != nil {
		return err
	}
	if op == "events.reference" && !c.json {
		var ref struct{ Markdown string }
		if json.Unmarshal(raw, &ref) == nil {
			c.out("%s", ref.Markdown)
			return nil
		}
	}
	c.printJSON(raw)
	return nil
}

// dotRule are the person's standing rules for Metis.
func (c *cli) dotRule(args []string) error {
	usage := usageErr("harnessly dot rule list|set --instruction TEXT [--title TEXT] [--scope SCOPE]|delete ID")
	if len(args) == 0 {
		return usage
	}
	f, err := parseFlags(args[1:], map[string]string{"instruction": "instruction", "title": "title", "scope": "scope"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	switch args[0] {
	case "list":
	case "set":
		if f.values["instruction"] == "" {
			return usage
		}
		for k, v := range f.values {
			body[k] = v
		}
	case "delete":
		if len(f.pos) != 1 {
			return usage
		}
		body["id"] = f.pos[0]
	default:
		return usage
	}
	raw, err := c.watchOp("rule."+args[0], body)
	if err != nil {
		return err
	}
	c.printJSON(raw)
	return nil
}

func (c *cli) dotBus(args []string) error {
	if len(args) == 0 {
		return usageErr("harnessly dot bus events|event SEQ|triggers|mode|subscriptions")
	}
	f, err := parseFlags(args[1:], map[string]string{"type": "type", "source": "source", "connection": "connection",
		"thread": "thread", "limit": "limit", "before": "before", "mode": "mode"})
	if err != nil {
		return err
	}
	body := map[string]any{}
	op := ""
	switch args[0] {
	case "events":
		op = "bus.events"
		if v := f.values["type"]; v != "" {
			body["types"] = strings.Split(v, ",")
		}
		if v := f.values["source"]; v != "" {
			body["sources"] = strings.Split(v, ",")
		}
		if v := f.values["thread"]; v != "" {
			body["threads"] = strings.Split(v, ",")
		}
		if v := f.values["connection"]; v != "" {
			body["connection"] = v
		}
		if n, err := strconv.Atoi(f.values["limit"]); err == nil {
			body["limit"] = n
		}
		if n, err := strconv.ParseInt(f.values["before"], 10, 64); err == nil {
			body["before"] = n
		}
	case "event":
		op = "bus.event"
		if len(f.pos) == 0 {
			return usageErr("harnessly dot bus event SEQ")
		}
		n, err := strconv.ParseInt(f.pos[0], 10, 64)
		if err != nil {
			return usageErr("SEQ is the event's number in the journal")
		}
		body["seq"] = n
	case "triggers":
		op = "bus.triggers"
	case "mode":
		op = "bus.mode"
		body["source"], body["type"], body["connection"], body["mode"] = f.values["source"], f.values["type"], f.values["connection"], f.values["mode"]
		if f.values["source"] == "" || f.values["type"] == "" || f.values["mode"] == "" {
			return usageErr("harnessly dot bus mode --source S --type T [--connection C] --mode digest|notify|agent|off")
		}
	case "subscriptions":
		op = "bus.subscriptions"
	default:
		return usageErr("unknown dot bus command %q", args[0])
	}
	raw, err := c.watchOp(op, body)
	if err != nil {
		return err
	}
	c.printJSON(raw)
	return nil
}
