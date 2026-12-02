package design

import (
	"encoding/json"
	"fmt"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/mcpserver"
)

// The agent's tools over the zoom track of a scene's recording (A): the CLI's twins.

const screenToolNote = "The camera of a recorded interface (tkScreen) as data of the scene: each zoom has a time (seconds from the scene's start), " +
	"the centre of the area as fractions of the recorded page (0..1 from the top left; a logged click at x px is x / viewport width) and how close (zoom 2 shows half the page). "

func videoScreenTools(scene *jsvalue.Object) []any {
	zoomProps := func(add bool) *jsvalue.Object {
		p := jsvalue.NewObject("scene", scene)
		if add {
			p.Set("id", videoStr("A name for it (lower case, dashes); omit to get zoom-1, zoom-2..."))
		} else {
			p.Set("id", videoStr("The zoom's id (from sinopia_screen_list)."))
			p.Set("force", videoBool("Change it even if a person edited it. Only when the person asked for this change."))
		}
		p.Set("at", videoNum("Seconds from the scene's start when the camera starts going in."))
		p.Set("out", videoNum("Seconds from the scene's start when it starts coming back out."))
		p.Set("x", videoNum("Centre of the area, fraction of the page's width (0..1)."))
		p.Set("y", videoNum("Centre of the area, fraction of the page's height (0..1)."))
		p.Set("zoom", videoNum("How close, 1.05..4 (1.7 by default)."))
		p.Set("ease", videoNum("Seconds the camera takes to go in and to come out, 0..2 (0.7 by default)."))
		return p
	}
	return []any{
		videoTool("sinopia_screen_list", screenToolNote+"Answers the scene's zooms with who edited each last, or null when the camera is still the board's own (automatic). Read this before changing one.",
			jsvalue.NewObject("scene", scene), "scene"),
		videoTool("sinopia_screen_add", screenToolNote+"Adds a zoom; at and out are required. The first zoom turns the board's own camera off: from then on the camera is only the scene's zooms, so add every zoom the scene needs. Zooms may not overlap in time.",
			zoomProps(true), "scene", "at", "out"),
		videoTool("sinopia_screen_set", "Change a zoom (only the fields you name). A zoom a person edited is left as it is unless force is true (only when the person asked).",
			zoomProps(false), "scene", "id"),
		videoTool("sinopia_screen_remove", "Remove a zoom. One a person edited stays unless force is true (only when the person asked). With all removed the camera stays on the whole page; reset gives the board's camera back.",
			jsvalue.NewObject("scene", scene, "id", videoStr("The zoom's id."), "force", videoBool("Remove even if a person edited it.")), "scene", "id"),
		videoTool("sinopia_screen_reset", "Drop the scene's zooms: the camera is the board's own again. Refused while a person's zoom is there, unless force (only when the person asked).",
			jsvalue.NewObject("scene", scene, "force", videoBool("Drop even zooms a person edited.")), "scene"),
	}
}

func isScreenTool(name string) bool {
	switch name {
	case "sinopia_screen_list", "sinopia_screen_add", "sinopia_screen_set", "sinopia_screen_remove", "sinopia_screen_reset":
		return true
	}
	return false
}

// zoomPatchOf turns a tool's arguments into a patch of the store: seconds become ms.
func zoomPatchOf(args *jsvalue.Object) (map[string]json.RawMessage, string) {
	patch := map[string]json.RawMessage{}
	for _, k := range videoZoomFieldNames {
		if args == nil {
			break
		}
		v, ok := args.Get(k)
		if !ok {
			continue
		}
		n, isNum := v.(float64)
		if !isNum {
			return nil, k + " is a number"
		}
		var raw []byte
		switch k {
		case "at", "out", "ease":
			if n < 0 {
				return nil, k + " is seconds, 0 or more"
			}
			raw, _ = json.Marshal(secondsMs(n))
		default:
			raw, _ = json.Marshal(n)
		}
		patch[k] = raw
	}
	return patch, ""
}

func (t VideoTools) screen(name string, args *jsvalue.Object) *jsvalue.Object {
	scene := argStr(args, "scene")
	if scene == "" {
		return mcpserver.TextResult("scene is expected", true)
	}
	action := map[string]string{"sinopia_screen_list": "ls", "sinopia_screen_add": "add", "sinopia_screen_set": "set",
		"sinopia_screen_remove": "rm", "sinopia_screen_reset": "reset"}[name]
	patch, msg := zoomPatchOf(args)
	if msg != "" {
		return mcpserver.TextResult(msg, true)
	}
	out, err := t.L.videoScreenDo(t.Project, scene, action, argStr(args, "id"), patch, nil, argBool(args, "force"), VideoAuthorAgent)
	if err != nil {
		return mcpserver.TextResult(err.Error(), true)
	}
	switch action {
	case "ls":
		if out.Screen == nil {
			return mcpserver.TextResult("null: the camera is the board's own (tkScreen's camera option, automatic by default). sinopia_screen_add makes the camera the scene's zooms.", false)
		}
		return videoJSONResult(out.Screen)
	case "rm", "reset":
		if out.Screen == nil {
			return mcpserver.TextResult("Done: the camera is the board's own again.", false)
		}
		return mcpserver.TextResult(fmt.Sprintf("Removed. The scene has %d zooms.", len(out.Screen.Zooms)), false)
	}
	return videoJSONResult(out.Zoom)
}
