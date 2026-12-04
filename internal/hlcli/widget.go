package hlcli

import (
	"encoding/json"
	"fmt"
	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/sidewidget"
)

// harnessly widget: what an agent shows in the feed of the chat it runs in (internal/apps/widgets.go).
//
//	harnessly widget show <app>/<view> [--data JSON|@file|-] [--id ID] [--title T]
//	harnessly widget render --title T --html @file [--css @file] [--js @file] [--data JSON|@file|-] [--id ID]
//	harnessly widget list
//	harnessly widget remove <id>
//	harnessly widget create <name> --title T [--sources limits,machine,subagents] [--smart "request"] [--every MIN] …
//	harnessly widget update <name> [the same flags]
//	harnessly widget list --side
//	harnessly widget remove --side <name>
//	harnessly widget catalog [TYPE|icons] [--json]
//	harnessly widget check [JSON|@file|-] [--json]
//
// The same --id again changes that widget where it stands. A widget's answer is the line «widget <id> shown»: the feed
// draws the widget under the command's step; shown again it answers «widget <id> changed» and draws nothing new.

const widgetUsage = `harnessly widget — a widget in the feed of this chat

  harnessly widget show <app>/<view> [--data JSON|@file|-] [--id ID] [--title T]
      an app's view for the chat (its card), drawn with the data; the app has to be on in this chat
  harnessly widget render --title T --html @file [--css @file] [--js @file] [--data JSON|@file|-] [--id ID]
      a widget you write: the body's markup, its style and a classic script; no network, window.echarts and
      window.widgetData are there, harnessly.connect() gives hl.chat.send(text)
  harnessly widget tree [JSON|@file|-] [--id ID] [--title T]
      a widget of the design's primitives, drawn natively in the design system (prefer it to render): a tree
      with a card root, checked first (harnessly widget check); harnessly widget catalog lists the primitives
  harnessly widget list
  harnessly widget remove <id>

  --id ID   the same id changes that widget where it stands (lower-case latin letters, digits, - and _, up to 40)
  @file     reads the value from a file; - reads it from stdin

harnessly widget — a widget under the chat's right column (the person's computers, every chat)

  harnessly widget create <name> --title T [--sources limits,machine,subagents] [--smart "request"] [--every MIN]
                          [--scope chat|global] [--size s|m|l] [--refresh SEC] [--icon NAME] [--tree @file] [--html @file] [--css @file] [--js @file]
      a small card the person keeps under the right column; it joins their widgets by itself.
      --sources  the host's data it is given: limits (5 h and week left), machine (CPU, memory, disk),
                 subagents (delegated chats at work)
      --scope    chat (default): shown in this chat, and where the person pins it; global: in every chat
      --smart    a request a model answers over those data in a few short lines, every --every minutes (5..1440,
                 default 30) and at once on the card's button
      --tree     the card as a tree of the design's primitives (best): drawn natively, see harnessly widget catalog
      --html/--css/--js  your own page (optional): hl.context.data = {sources, smart}, hl.on('context', fn);
                 sandboxed: no network, no secrets, no chats
  harnessly widget update <name> [the same flags]   only what is given changes
  harnessly widget list --side
  harnessly widget remove --side <name>

  Built-in widgets (Лимиты, Машина, Подчаты, Выкат, Заметка, Часы) are added by the person from «+ Виджет».

harnessly widget — the catalog of widget primitives and the check before showing one

  ` + widgetCatalogUsage

func (c *cli) widget(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(c.env.Stdout, widgetUsage)
		return nil
	}
	switch {
	case args[0] == "catalog":
		return c.widgetCatalog(args[1:])
	case args[0] == "check":
		return c.widgetCheck(args[1:])
	case args[0] == "create" || args[0] == "update":
		return c.sideWidgetSave(args[0], args[1:])
	case (args[0] == "list" || args[0] == "ls") && len(args) > 1 && args[1] == "--side":
		return c.sideWidgetList()
	case (args[0] == "remove" || args[0] == "rm") && len(args) == 3 && args[1] == "--side":
		return c.sideWidgetPost(map[string]any{"op": "remove", "name": args[2]})
	}
	session := c.session()
	if session == "" {
		return errNoPane
	}
	switch args[0] {
	case "show", "render":
		return c.widgetShow(args[0], args[1:], session)
	case "tree":
		return c.widgetTreeShow(args[1:], session)
	case "list", "ls":
		status, raw, err := c.call("GET", "/api/cli/apps/widgets", url.Values{"session": {session}}, nil)
		if err != nil {
			return err
		}
		if status != 200 {
			return widgetRefused(status, raw)
		}
		var out struct {
			Widgets []struct {
				ID, Kind, App, View, Title string
				Rev                        int
			} `json:"widgets"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		for _, w := range out.Widgets {
			what := w.App + "/" + w.View
			if w.Kind == "html" {
				what = "html"
			}
			_, _ = fmt.Fprintf(c.env.Stdout, "%s\t%s\trev %d\t%s\n", w.ID, what, w.Rev, w.Title)
		}
		return nil
	case "remove", "rm":
		if len(args) != 2 {
			return usageErr("harnessly widget remove <id>")
		}
		status, raw, err := c.call("POST", "/api/cli/apps/widgets/remove", nil, map[string]any{"session": session, "id": args[1]})
		if err != nil {
			return err
		}
		if status != 200 {
			return widgetRefused(status, raw)
		}
		_, _ = fmt.Fprintf(c.env.Stdout, "widget %s removed\n", args[1])
		return nil
	}
	return usageErr("unknown widget command %q (show, render, list, remove, create, update)", args[0])
}

// sideWidgetSave is `harnessly widget create|update <name> …` (internal/sidewidget): the flags make the spec, or the
// patch of an update (only the flags given).
func (c *cli) sideWidgetSave(op string, args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usageErr("harnessly widget %s <name> --title T [--sources …] [--smart …] (see harnessly widget --help)", op)
	}
	name := args[0]
	fields := map[string]any{}
	for i := 1; i < len(args); i++ {
		flag, inline, hasInline := strings.Cut(args[i], "=")
		if !strings.HasPrefix(flag, "--") {
			return usageErr("unexpected %q (see harnessly widget --help)", args[i])
		}
		v := inline
		if !hasInline {
			if i+1 >= len(args) {
				return usageErr("%s needs a value", flag)
			}
			i++
			v = args[i]
		}
		val, err := c.widgetValue(v)
		if err != nil {
			return err
		}
		key := strings.TrimPrefix(flag, "--")
		switch key {
		case "title", "icon", "smart", "size", "html", "css":
			fields[key] = val
		case "tree":
			obj, findings := widgetcatalog.CheckTreeRaw([]byte(val))
			if len(findings) > 0 {
				return fail("fix the widget tree:\n%s", widgetcatalog.Format(findings))
			}
			fields[key] = obj
		case "scope":
			if val != "chat" && val != "global" {
				return usageErr("--scope is chat or global")
			}
			fields[key] = val
		case "js", "script":
			fields["js"] = val
		case "every", "refresh":
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil {
				return usageErr("--%s is a whole number", key)
			}
			fields[key] = n
		case "sources":
			list := []string{}
			for _, s := range strings.Split(val, ",") {
				if s = strings.TrimSpace(s); s != "" {
					list = append(list, s)
				}
			}
			fields["sources"] = list
		default:
			return usageErr("unknown flag %s (see harnessly widget --help)", flag)
		}
	}
	if h, _ := fields["html"].(string); strings.Contains(strings.ToLower(h), "<script") {
		return usageErr("put the script in --js, not in the markup: the widget's page takes no inline script")
	}
	// The chat this terminal runs: a widget is made for it unless --scope global.
	session := c.session()
	if op == "create" {
		fields["name"] = name
		return c.sideWidgetPost(map[string]any{"op": "create", "spec": fields, "session": session})
	}
	return c.sideWidgetPost(map[string]any{"op": "update", "name": name, "patch": fields, "session": session})
}

func (c *cli) sideWidgetPost(body map[string]any) error {
	status, raw, err := c.call("POST", "/api/cli/apps/side-widgets", nil, body)
	if err != nil {
		return err
	}
	var out struct{ Error, Message string }
	_ = json.Unmarshal(raw, &out)
	if status != 200 {
		if out.Message != "" {
			return fail("%s", out.Message)
		}
		return fail("the machine answered %d", status)
	}
	_, _ = fmt.Fprintln(c.env.Stdout, out.Message)
	return nil
}

func (c *cli) sideWidgetList() error {
	status, raw, err := c.call("GET", "/api/cli/apps/side-widgets", nil, nil)
	if err != nil {
		return err
	}
	if status != 200 {
		return fail("the machine answered %d", status)
	}
	var out struct {
		Widgets []sidewidget.Info `json:"widgets"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if len(out.Widgets) == 0 {
		_, _ = fmt.Fprintln(c.env.Stdout, "no widgets made by agents")
	}
	for _, w := range out.Widgets {
		_, _ = fmt.Fprintln(c.env.Stdout, sidewidget.ListLine(w))
	}
	return nil
}

// widgetValue is a flag's value: as written, @file read from the file, - read from stdin.
func (c *cli) widgetValue(v string) (string, error) {
	switch {
	case v == "-":
		raw, err := io.ReadAll(io.LimitReader(c.env.Stdin, 1<<20))
		return string(raw), err
	case strings.HasPrefix(v, "@"):
		path := v[1:]
		if !strings.HasPrefix(path, "/") && c.env.Cwd != "" {
			path = c.env.Cwd + "/" + path
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return "", fail("cannot read %s: %v", v[1:], err)
		}
		return string(raw), nil
	}
	return v, nil
}

func (c *cli) widgetShow(cmd string, args []string, session string) error {
	body := map[string]any{"session": session}
	if cmd == "render" {
		body["kind"] = "html"
	} else {
		body["kind"] = "view"
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, inline, hasInline := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "--") {
			if cmd != "show" || body["app"] != nil {
				return usageErr("unexpected %q (see harnessly widget --help)", a)
			}
			app, view, ok := strings.Cut(a, "/")
			if !ok || app == "" || view == "" {
				return usageErr("show takes <app>/<view>, the app's view for the chat")
			}
			body["app"], body["view"] = app, view
			continue
		}
		v := inline
		if !hasInline {
			if i+1 >= len(args) {
				return usageErr("%s needs a value", name)
			}
			i++
			v = args[i]
		}
		val, err := c.widgetValue(v)
		if err != nil {
			return err
		}
		switch name {
		case "--id":
			body["id"] = val
		case "--title":
			body["title"] = val
		case "--data":
			if !json.Valid([]byte(val)) {
				return usageErr("--data is JSON (or @file of JSON)")
			}
			body["data"] = json.RawMessage(val)
		case "--html":
			body["html"] = val
		case "--css":
			body["css"] = val
		case "--js", "--script":
			body["script"] = val
		default:
			return usageErr("unknown flag %s (see harnessly widget --help)", name)
		}
	}
	if cmd == "show" && body["app"] == nil {
		return usageErr("harnessly widget show <app>/<view> [--data JSON]")
	}
	if cmd == "render" && (body["html"] == nil || body["title"] == nil) {
		return usageErr("harnessly widget render --title T --html @file [--css @file] [--js @file]")
	}
	out, err := c.saveChatWidget(body)
	if err != nil {
		return err
	}
	// The words the host's tools answer with too (apps.WidgetAnswer): the feed draws a widget under the step that showed it.
	if out.Rev > 1 {
		_, _ = fmt.Fprintf(c.env.Stdout, "widget %s changed\n", out.ID)
	} else {
		_, _ = fmt.Fprintf(c.env.Stdout, "widget %s shown\n", out.ID)
	}
	return nil
}

type chatWidgetSaved struct {
	ID  string `json:"id"`
	Rev int    `json:"rev"`
}

func (c *cli) saveChatWidget(body map[string]any) (chatWidgetSaved, error) {
	var out chatWidgetSaved
	if h, _ := body["html"].(string); strings.Contains(strings.ToLower(h), "<script") {
		return out, usageErr("put the script in --js, not in the markup: the widget's page takes no inline script")
	}
	status, raw, err := c.call("POST", "/api/cli/apps/widgets", nil, body)
	if err != nil {
		return out, err
	}
	if status != 200 {
		return out, widgetRefused(status, raw)
	}
	err = json.Unmarshal(raw, &out)
	return out, err
}

func widgetRefused(status int, raw []byte) error {
	var e struct{ Error, Message string }
	_ = json.Unmarshal(raw, &e)
	switch e.Error {
	case "bad-tree":
		return fail("fix the widget and show it again:\n%s", e.Message)
	case "bad-widget":
		return fail("the widget is past its limits: id up to 40 of a-z 0-9 - _, title 120, data JSON 64 KB, html 128 KB, css 64 KB, js 256 KB")
	case "too-many-widgets":
		return fail("this chat keeps as many widgets as it may: change one with --id")
	case "another-widget":
		return fail("that id is another widget's: give a new --id")
	case "not-on":
		return fail("the app is not on in this chat")
	case "no-view":
		return fail("the app has no such view for the chat")
	case "no-chat":
		return fail("this tab runs no chat")
	case "no-widget":
		return fail("no such widget in this chat")
	}
	if e.Message != "" {
		return fail("%s", e.Message)
	}
	return fail("the widget was refused (%d %s)", status, e.Error)
}

func (c *cli) widgetTreeShow(args []string, session string) error {
	body := map[string]any{"session": session, "kind": "tree"}
	src := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "--") || a == "-" {
			if src != "" {
				return usageErr("unexpected %q (see harnessly widget --help)", a)
			}
			src = a
			continue
		}
		name, v, has := strings.Cut(a, "=")
		if !has {
			if i+1 >= len(args) {
				return usageErr("%s needs a value", name)
			}
			i++
			v = args[i]
		}
		switch name {
		case "--id":
			body["id"] = v
		case "--title":
			body["title"] = v
		default:
			return usageErr("unknown flag %s (see harnessly widget --help)", name)
		}
	}
	if src == "" {
		src = "-"
	}
	raw, err := c.widgetValue(src)
	if err != nil {
		return err
	}
	obj, findings := widgetcatalog.CheckTreeRaw([]byte(raw))
	if len(findings) > 0 {
		return fail("fix the widget and show it again:\n%s", widgetcatalog.Format(findings))
	}
	if t, _ := obj["props"].(map[string]any); t != nil && body["title"] == nil {
		if title, _ := t["title"].(string); title != "" {
			body["title"] = title
		}
	}
	body["data"] = json.RawMessage(raw)
	out, err := c.saveChatWidget(body)
	if err != nil {
		return err
	}
	if out.Rev > 1 {
		_, _ = fmt.Fprintf(c.env.Stdout, "widget %s changed\n", out.ID)
	} else {
		_, _ = fmt.Fprintf(c.env.Stdout, "widget %s shown\n", out.ID)
	}
	return nil
}
