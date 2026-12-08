package hlcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// harnessly widget catalog / check: what a widget may be built of, and the check an agent runs on
// its widget before it shows it. Both work without a chat: they read the catalog built into the binary.

const widgetCatalogUsage = `harnessly widget catalog [TYPE | icons] [--json]
      the primitives and the blocks of the catalog with their fields; TYPE prints one with its schema and
      examples (a block also as the tree of primitives it expands into); icons lists the icon names
  harnessly widget check [JSON | @file | -] [--render] [--json]
      checks a widget — a tree of primitives with a card root or a block {type, version, props} — before you
      show it: exit 0 and «ok», or one line per finding «Wxxx path: what is wrong». Fix by the code and check again.
      --render also draws it (both themes, 320 and 560 px) and measures it: W301 sticks out, W302 taller than
      480 px, W303 faint text, W304 the page failed, W305 nothing drawn; it prints the pictures' paths to look at
  harnessly widget check --html @file [--css @file] [--json]
      checks a widget of your own markup (render, a side widget's --html) for the design: W201 a colour written
      out, W202 inline style, W203 an unknown token, W204 a font of its own, W205 a fixed width over 320 px,
      W206 inline script. harnessly widget catalog tokens lists the tokens.`

func (c *cli) widgetCatalog(args []string) error {
	asJSON := c.json
	var rest []string
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else {
			rest = append(rest, a)
		}
	}
	out := c.env.Stdout
	if len(rest) == 0 {
		if asJSON {
			return writeJSON(out, map[string]any{"primitives": widgetcatalog.Primitives(), "blocks": widgetcatalog.Blocks()})
		}
		_, _ = fmt.Fprint(out, widgetcatalog.TreePrompt()+"\n"+widgetcatalog.Prompt()+"\nharnessly widget catalog TYPE shows one with its schema and examples.\n")
		return nil
	}
	name := rest[0]
	if name == "tokens" {
		_, _ = fmt.Fprintln(out, strings.Join(widgetcatalog.Tokens(), " "))
		return nil
	}
	if name == "icons" {
		if asJSON {
			return writeJSON(out, widgetcatalog.Icons())
		}
		_, _ = fmt.Fprintln(out, strings.Join(widgetcatalog.Icons(), " "))
		return nil
	}
	if p, ok := widgetcatalog.LookupPrimitive(name); ok {
		return writeJSON(out, p)
	}
	if b, ok := widgetcatalog.Lookup(name); ok {
		trees := make([]map[string]any, 0, len(b.Fixtures))
		for _, f := range b.Fixtures {
			raw, _ := json.Marshal(map[string]any{"type": b.Type, "version": b.Version, "props": f.Props})
			var obj map[string]any
			_ = json.Unmarshal(raw, &obj)
			trees = append(trees, widgetcatalog.Expand(obj))
		}
		return writeJSON(out, map[string]any{"block": b, "expandsInto": trees})
	}
	return usageErr("%q is neither a primitive nor a block; primitives: %s; blocks: %s", name,
		strings.Join(widgetcatalog.PrimitiveTypes(), ", "), strings.Join(widgetcatalog.Types(), ", "))
}

func (c *cli) widgetCheck(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		c.out("%s\n", widgetCatalogUsage)
		return nil
	}
	asJSON, render := c.json, false
	src, page, htmlSrc, cssSrc, shotsDir := "", "", "", "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, v, has := strings.Cut(a, "=")
		needs := func() (string, error) {
			if has {
				return v, nil
			}
			if i+1 >= len(args) {
				return "", usageErr("%s needs a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch name {
		case "--json":
			asJSON = true
		case "--render":
			render = true
		case "--page":
			page, err = needs()
		case "--shots":
			shotsDir, err = needs()
		case "--html":
			htmlSrc, err = needs()
		case "--css":
			cssSrc, err = needs()
		default:
			if strings.HasPrefix(a, "--") {
				return usageErr("unknown flag %s (see harnessly widget --help)", a)
			}
			if src == "" {
				src = a
			}
		}
		if err != nil {
			return err
		}
	}
	var findings []widgetcatalog.Error
	var shots []string
	if htmlSrc != "" || cssSrc != "" {
		// A widget of its own markup: the W2xx check of its style.
		html, css := "", ""
		var err error
		if htmlSrc != "" {
			if html, err = c.widgetValue(htmlSrc); err != nil {
				return err
			}
		}
		if cssSrc != "" {
			if css, err = c.widgetValue(cssSrc); err != nil {
				return err
			}
		}
		findings = widgetcatalog.CheckStyle(html, css)
	} else {
		if src == "" {
			src = "-"
		}
		raw, err := c.widgetValue(src)
		if err != nil {
			return err
		}
		var obj map[string]any
		if len(raw) > widgetcatalog.MaxTreeBytes {
			findings = []widgetcatalog.Error{{Code: widgetcatalog.CodeTree, Msg: fmt.Sprintf("widget is longer than %d KiB", widgetcatalog.MaxTreeBytes>>10)}}
		} else if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
			findings = []widgetcatalog.Error{{Code: widgetcatalog.CodeEnvelope, Msg: "widget is not a JSON object"}}
		} else {
			findings = widgetcatalog.CheckTree(obj)
		}
		// The render check only of a widget that passed the schema: a broken tree draws nothing worth measuring.
		if render && len(findings) == 0 {
			if page == "" {
				base, _, err := c.endpoint()
				if err != nil {
					return err
				}
				page = base
			}
			if shotsDir == "" {
				shotsDir, _ = os.MkdirTemp("", "widget-check-")
			}
			var err error
			findings, shots, err = renderWidget(context.Background(), strings.TrimRight(page, "/"), obj, shotsDir)
			if err != nil {
				return fail("%s", err.Error())
			}
		}
	}
	if asJSON {
		list := make([]map[string]string, len(findings))
		for i, f := range findings {
			list[i] = map[string]string{"code": f.Code, "path": f.Path, "message": f.Msg}
		}
		if err := writeJSON(c.env.Stdout, map[string]any{"ok": len(findings) == 0, "findings": list, "shots": shots}); err != nil {
			return err
		}
	} else {
		if len(findings) == 0 {
			_, _ = fmt.Fprintln(c.env.Stdout, "ok")
		} else {
			_, _ = fmt.Fprintln(c.env.Stdout, widgetcatalog.Format(findings))
		}
		if len(shots) > 0 {
			_, _ = fmt.Fprintln(c.env.Stdout, "pictures: "+strings.Join(shots, " "))
		}
	}
	if len(findings) > 0 {
		return exitCode(1)
	}
	return nil
}

func writeJSON(w interface{ Write([]byte) (int, error) }, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(raw, '\n'))
	return err
}
