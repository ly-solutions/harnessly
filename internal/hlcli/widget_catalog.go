package hlcli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

// harnessly widget catalog / check: what a widget may be built of, and the check an agent runs on
// its widget before it shows it. Both work without a chat: they read the catalog built into the binary.

const widgetCatalogUsage = `harnessly widget catalog [TYPE | icons] [--json]
      the primitives and the blocks of the catalog with their fields; TYPE prints one with its schema and
      examples (a block also as the tree of primitives it expands into); icons lists the icon names
  harnessly widget check [JSON | @file | -] [--json]
      checks a widget — a tree of primitives with a card root or a block {type, version, props} — before you
      show it: exit 0 and «ok», or one line per finding «Wxxx path: what is wrong». Fix by the code and check again.`

func (c *cli) widgetCatalog(args []string) error {
	asJSON := false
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
	asJSON := false
	src := ""
	for _, a := range args {
		if a == "--json" {
			asJSON = true
		} else if src == "" {
			src = a
		}
	}
	if src == "" {
		src = "-"
	}
	raw, err := c.widgetValue(src)
	if err != nil {
		return err
	}
	var obj map[string]any
	var findings []widgetcatalog.Error
	if len(raw) > widgetcatalog.MaxTreeBytes {
		findings = []widgetcatalog.Error{{Code: widgetcatalog.CodeTree, Msg: fmt.Sprintf("widget is longer than %d KiB", widgetcatalog.MaxTreeBytes>>10)}}
	} else if json.Unmarshal([]byte(raw), &obj) != nil || obj == nil {
		findings = []widgetcatalog.Error{{Code: widgetcatalog.CodeEnvelope, Msg: "widget is not a JSON object"}}
	} else {
		findings = widgetcatalog.CheckTree(obj)
	}
	if asJSON {
		list := make([]map[string]string, len(findings))
		for i, f := range findings {
			list[i] = map[string]string{"code": f.Code, "path": f.Path, "message": f.Msg}
		}
		if err := writeJSON(c.env.Stdout, map[string]any{"ok": len(findings) == 0, "findings": list}); err != nil {
			return err
		}
	} else if len(findings) == 0 {
		_, _ = fmt.Fprintln(c.env.Stdout, "ok")
	} else {
		_, _ = fmt.Fprintln(c.env.Stdout, widgetcatalog.Format(findings))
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
