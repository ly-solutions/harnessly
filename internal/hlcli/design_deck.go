package hlcli

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/ly-solutions/harnessly/internal/design"
)

const designDeckUsage = "design deck <project> [--colors bg=#RRGGBB,ink=#RRGGBB,acc=#RRGGBB | --theme ID] [--font inter|golos|serif] [--force]"

// designDeck is "design deck <project>": the look of a presentation, one for all its slides. Without flags it says what
// the look is.
func (c *cli) designDeck(args []string) error {
	rest, on := switches(args, "force")
	f, err := parseFlags(rest, map[string]string{"colors": "colors", "theme": "theme", "font": "font"})
	if err != nil {
		return err
	}
	if len(f.pos) != 1 || (f.values["colors"] != "" && f.values["theme"] != "") {
		return usageErr(designDeckUsage)
	}
	body := map[string]any{"action": "deck", "project": f.pos[0], "force": on["force"]}
	for _, k := range []string{"theme", "font"} {
		if v := f.values[k]; v != "" {
			body[k] = v
		}
	}
	if v := f.values["colors"]; v != "" {
		for _, part := range strings.Split(v, ",") {
			k, colour, ok := strings.Cut(strings.TrimSpace(part), "=")
			if !ok || (k != "bg" && k != "ink" && k != "acc") {
				return usageErr(designDeckUsage)
			}
			body[k] = colour
		}
	}
	raw, err := c.request(http.MethodPost, designPagesPath, nil, body)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out design.DeckLookAnswer
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	picked := ""
	if out.Picked {
		picked = " (picked by the person)"
	}
	c.out("Theme %s, font %s%s. Themes: %s\n", out.Theme, out.Font, picked, strings.Join(out.Themes, ", "))
	keys := make([]string, 0, len(out.Vars))
	for k := range out.Vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		c.out("  %s\t%s\n", k, out.Vars[k])
	}
	return nil
}
