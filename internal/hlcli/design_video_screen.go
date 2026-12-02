package hlcli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/ly-solutions/harnessly/internal/design"
)

// `design video screen ls|add|set|rm|reset` (A): the camera of a scene's recorded interface as zooms on the time
// line. Times are counted from the scene's start; x and y are the centre of the area as fractions of the recorded page.
// A zoom a person edited is not changed unless --force is given.

const designVideoScreenPath = "/api/cli/design/video/screen"

var screenFlags = map[string]string{"at": "at", "out": "out", "x": "x", "y": "y", "zoom": "zoom", "ease": "ease", "id": "id"}

func (c *cli) videoScreen(args []string) error {
	if len(args) == 0 {
		return usageErr("design video screen needs a subcommand: ls, add, set, rm, reset")
	}
	sub, rest := args[0], args[1:]
	rest, on := switches(rest, "force")
	f, err := parseFlags(rest, screenFlags)
	if err != nil {
		return err
	}
	switch sub {
	case "ls", "list":
		if len(f.pos) != 2 {
			return usageErr("design video screen ls <project> <scene>")
		}
		return c.screenCall(map[string]any{"project": f.pos[0], "page": f.pos[1], "action": "ls"}, "")
	case "add", "new":
		if len(f.pos) != 2 || f.values["at"] == "" || f.values["out"] == "" {
			return usageErr("design video screen add <project> <scene> --at 2s --out 5s [--x 0.5 --y 0.5] [--zoom 1.7] [--ease 0.7s] [--id NAME]")
		}
		body, err := screenBody(f)
		if err != nil {
			return err
		}
		body["project"], body["page"], body["action"] = f.pos[0], f.pos[1], "add"
		return c.screenCall(body, "Zoom added")
	case "set", "edit":
		if len(f.pos) != 3 {
			return usageErr("design video screen set <project> <scene> <id> [--at 2s] [--out 5s] [--x ..] [--y ..] [--zoom ..] [--ease ..] [--force]")
		}
		body, err := screenBody(f)
		if err != nil {
			return err
		}
		if len(body) == 0 {
			return usageErr("design video screen set needs something to change")
		}
		body["project"], body["page"], body["id"], body["action"], body["force"] = f.pos[0], f.pos[1], f.pos[2], "set", on["force"]
		return c.screenCall(body, "Zoom changed")
	case "rm", "remove", "delete":
		if len(f.pos) != 3 {
			return usageErr("design video screen rm <project> <scene> <id> [--force]")
		}
		return c.screenCall(map[string]any{"project": f.pos[0], "page": f.pos[1], "id": f.pos[2], "action": "rm", "force": on["force"]}, "Zoom removed")
	case "reset":
		if len(f.pos) != 2 {
			return usageErr("design video screen reset <project> <scene> [--force]")
		}
		return c.screenCall(map[string]any{"project": f.pos[0], "page": f.pos[1], "action": "reset", "force": on["force"]}, "The camera is the board's own again")
	}
	return usageErr("unknown design video screen command %q", sub)
}

// screenBody is the options as the route's body: times in ms, the rest as numbers.
func screenBody(f *flags) (map[string]any, error) {
	body := map[string]any{}
	if v, ok := f.values["id"]; ok {
		body["id"] = v
	}
	for _, k := range []string{"at", "out", "ease"} {
		if v, ok := f.values[k]; ok {
			ms, err := parseVideoTime(v)
			if err != nil {
				return nil, usageErr("--%s: %v", k, err)
			}
			body[k] = ms
		}
	}
	for _, k := range []string{"x", "y", "zoom"} {
		if v, ok := f.values[k]; ok {
			n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil, usageErr("--%s: not a number: %q", k, v)
			}
			body[k] = n
		}
	}
	return body, nil
}

func (c *cli) screenCall(body map[string]any, verb string) error {
	raw, err := c.request(http.MethodPost, designVideoScreenPath, nil, body)
	if err != nil {
		return err
	}
	if c.json {
		c.printRaw(raw)
		return nil
	}
	var out struct {
		Screen *design.VideoScreen `json:"screen"`
		Zoom   *design.VideoZoom   `json:"zoom"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if verb != "" {
		if out.Zoom != nil {
			c.out("%s: %s\n", verb, out.Zoom.ID)
		} else {
			c.out("%s\n", verb)
		}
	}
	if out.Screen == nil {
		c.out("The camera is the board's own (tkScreen's camera option, automatic by default). \"screen add\" makes it the scene's zooms.\n")
		return nil
	}
	if len(out.Screen.Zooms) == 0 {
		c.out("No zooms: the camera stays on the whole page (\"screen reset\" gives the board's camera back).\n")
		return nil
	}
	for _, z := range out.Screen.Zooms {
		c.out("%s\n", zoomLine(z))
	}
	return nil
}

// zoomLine is one zoom: id, times, centre, how close, the ease and who edited it last.
func zoomLine(z design.VideoZoom) string {
	who := string(z.Author)
	if z.Author == design.VideoAuthorHuman {
		who = "human (a person edited it: --force to change)"
	}
	return fmt.Sprintf("%s\t%s-%s\tat %.3f,%.3f\tzoom %.2f\tease %s\t%s", z.ID, msText(z.At), msText(z.Out), z.X, z.Y, z.Zoom, msText(z.Ease), who)
}
