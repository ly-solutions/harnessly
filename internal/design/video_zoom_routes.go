package design

import (
	"encoding/json"
	"net/http"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/locale"
)

// The zoom track's routes (A), as the overlays' route: POST {page, action: ls|add|set|rm|replace|reset, id?,
// force?, zooms? (replace), ...the zoom's fields}. The page's route is a person, the CLI's the agent.

// VideoScreenAnswer is what the zoom routes answer: the scene's screen block as it now is (nil: the board's own camera)
// and the zoom the call made or changed.
type VideoScreenAnswer struct {
	Scene  *VideoScene  `json:"scene,omitempty"`
	Screen *VideoScreen `json:"screen"`
	Zoom   *VideoZoom   `json:"zoom"`
}

func (l *Library) videoScreenOp(project string, body *jsvalue.Object, actor VideoOverlayActor) (VideoScreenAnswer, error) {
	page, _ := strField(body, "page")
	action, _ := strField(body, "action")
	zid, _ := strField(body, "id")
	force, _ := Field(body, "force").(bool)
	patch, err := bodyPatch(body, videoZoomFieldNames...)
	if err != nil {
		return VideoScreenAnswer{}, deckErr(http400, "The body is not valid", "Тело запроса неверно")
	}
	var zooms []VideoZoom
	if action == "replace" {
		all, err := bodyPatch(body, "zooms")
		if err != nil {
			return VideoScreenAnswer{}, deckErr(http400, "The body is not valid", "Тело запроса неверно")
		}
		if raw, ok := all["zooms"]; ok {
			if err := json.Unmarshal(raw, &zooms); err != nil {
				return VideoScreenAnswer{}, zoomErr("zooms: a list of {at, out, x, y, zoom, ease}", "zooms — список {at, out, x, y, zoom, ease}")
			}
		}
	}
	return l.videoScreenDo(project, page, action, zid, patch, zooms, force, actor)
}

// videoScreenDo is the zoom route's work, for the route and the agent's tools.
func (l *Library) videoScreenDo(project, page, action, zid string, patch map[string]json.RawMessage, zooms []VideoZoom, force bool, actor VideoOverlayActor) (VideoScreenAnswer, error) {
	if page == "" {
		return VideoScreenAnswer{}, deckErr(http400, "page is expected", "Нужна page")
	}
	var (
		sc  VideoScene
		err error
	)
	switch action {
	case "ls", "":
		s, err := l.VideoScreenOf(project, page)
		if err != nil {
			return VideoScreenAnswer{}, err
		}
		return VideoScreenAnswer{Screen: s}, nil
	case "add":
		sc, zid, err = l.AddVideoZoom(project, page, zid, patch, actor)
	case "set":
		if zid == "" {
			return VideoScreenAnswer{}, deckErr(http400, "id is expected", "Нужен id зума")
		}
		sc, err = l.SetVideoZoom(project, page, zid, patch, actor, force)
	case "rm", "remove":
		if zid == "" {
			return VideoScreenAnswer{}, deckErr(http400, "id is expected", "Нужен id зума")
		}
		sc, err = l.RemoveVideoZoom(project, page, zid, actor, force)
	case "replace":
		sc, err = l.ReplaceVideoZooms(project, page, zooms, actor, force)
	case "reset":
		sc, err = l.ResetVideoScreen(project, page, actor, force)
	default:
		return VideoScreenAnswer{}, deckErr(http400, "action is ls, add, set, rm, replace or reset", "action — ls, add, set, rm, replace или reset")
	}
	if err != nil {
		return VideoScreenAnswer{}, err
	}
	out := VideoScreenAnswer{Scene: &sc, Screen: sc.Screen}
	if sc.Screen != nil && zid != "" {
		if i := zoomIndex(sc.Screen.Zooms, zid); i >= 0 {
			out.Zoom = &sc.Screen.Zooms[i]
		}
	}
	return out, nil
}

// VideoScreen is POST {artifact, page, action, ...} (edit): the VideoScreenAnswer. The edit is a person's.
func (a *API) VideoScreen(r *http.Request) Answer {
	body, id, no := a.videoGuarded(r, RoleEdit, http.MethodPost)
	if no != nil {
		return *no
	}
	out, err := a.L.videoScreenOp(id, body, VideoAuthorHuman)
	if err != nil {
		return a.deckFail(r, err, "save the zoom")
	}
	return JSON(r, http.StatusOK, out, noStore())
}

// CLIVideoScreen is POST {project, page, action, ...} (edit; ls: view): {project, ...the answer}. The edit is the agent's.
func (a *API) CLIVideoScreen(r *http.Request) Answer {
	raw, no := a.CLIGuard(r)
	if no != nil {
		return *no
	}
	h := noStore()
	if r.Method != http.MethodPost {
		h.Set("Allow", "POST")
		return Empty(http.StatusMethodNotAllowed, h)
	}
	body := Fields(raw)
	project, _ := strField(body, "project")
	need := RoleEdit
	if act, _ := strField(body, "action"); act == "ls" || act == "" {
		need = RoleView
	}
	if no := a.gate(r, project, need); no != nil {
		return *no
	}
	if project == "" {
		return JSON(r, http.StatusBadRequest, errorBody(locale.Pick("project is expected", "Нужен project")), h)
	}
	out, err := a.L.videoScreenOp(project, body, VideoAuthorAgent)
	if err != nil {
		return a.deckFail(r, err, "save the zoom")
	}
	out.Scene = nil
	return JSON(r, http.StatusOK, struct {
		Project string `json:"project"`
		VideoScreenAnswer
	}{project, out}, h)
}
