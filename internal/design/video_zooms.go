package design

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// The zoom track of a recorded interface (A): where the camera of a scene's recording (tkScreen) goes and when,
// as data in meta/scenes/<pageId>.json rather than code on the board. A person drags and stretches the zooms on the
// time line and moves the area on the frame; an agent edits them with `design video screen` and the sinopia_screen_*
// tools. The same rule as the overlays: a person's edit wins over an agent's unless the agent says force.
//
// A scene with a screen block in its meta has the camera of that block: the board's own camera option (auto or by
// hand) is set aside. A scene without one keeps the board's camera, and the player shows its automatic zooms as
// suggestions a person can take.
//
// Times are ms from the scene's start. X and Y are the centre of the area, fractions of the recorded page (0..1 from
// the top left); Zoom is how close (2 shows half the page's width). Ease is how long the camera takes to go in at At and
// to come back out at Out.

// VideoZoom is one zoom of the camera.
type VideoZoom struct {
	ID        string             `json:"id"`
	At        int64              `json:"at"`
	Out       int64              `json:"out"`
	X         float64            `json:"x"`
	Y         float64            `json:"y"`
	Zoom      float64            `json:"zoom"`
	Ease      int64              `json:"ease"`
	Author    VideoOverlayAuthor `json:"author"`
	UpdatedAt string             `json:"updatedAt"`
}

// VideoScreen is the camera of a scene's recording as data. An empty Zooms keeps the camera on the whole page.
type VideoScreen struct {
	Zooms []VideoZoom `json:"zooms"`
}

// The bounds of a zoom.
const (
	VideoZoomsMax    = 40
	VideoZoomMin     = 1.05
	VideoZoomMax     = 4
	VideoZoomMinMs   = 300
	VideoZoomEaseMax = 2000
	VideoZoomEase    = 700
	VideoZoomDefault = 1.7
)

func zoomErr(en, ru string, a ...any) error {
	return deckErr(http400, fmt.Sprintf(en, a...), fmt.Sprintf(ru, a...))
}

// ValidateVideoZoom checks one zoom against the bounds.
func ValidateVideoZoom(z VideoZoom) error {
	if !videoOverlayIDRe.MatchString(z.ID) {
		return zoomErr("zoom id %q: lower case letters, digits and dashes", "id зума %q: строчные буквы, цифры и дефисы", z.ID)
	}
	if z.At < 0 || z.At > VideoSceneDurMax {
		return zoomErr("%s: at is from 0 to 60 s", "%s: at — от 0 до 60 с", z.ID)
	}
	if z.Out-z.At < VideoZoomMinMs || z.Out > VideoSceneDurMax {
		return zoomErr("%s: out is at least 0.3 s after at and within 60 s", "%s: out — не раньше чем через 0,3 с после at и в пределах 60 с", z.ID)
	}
	if !finiteIn(z.X, 0, 1) || !finiteIn(z.Y, 0, 1) {
		return zoomErr("%s: x and y are fractions of the page, 0..1", "%s: x и y — доли страницы, 0..1", z.ID)
	}
	if !finiteIn(z.Zoom, VideoZoomMin, VideoZoomMax) {
		return zoomErr("%s: zoom is from 1.05 to 4", "%s: zoom — от 1,05 до 4", z.ID)
	}
	if z.Ease < 0 || z.Ease > VideoZoomEaseMax {
		return zoomErr("%s: ease is from 0 to 2000 ms", "%s: ease — от 0 до 2000 мс", z.ID)
	}
	if z.Author != VideoAuthorHuman && z.Author != VideoAuthorAgent {
		return zoomErr("%s: author is human or agent", "%s: author — human или agent", z.ID)
	}
	return nil
}

// ValidateVideoScreen checks the zooms: each in bounds, ids unique, and no two at the same time (one camera).
func ValidateVideoScreen(s *VideoScreen) error {
	if s == nil {
		return nil
	}
	if len(s.Zooms) > VideoZoomsMax {
		return zoomErr("at most %d zooms in a scene", "в сцене не больше %d зумов", VideoZoomsMax)
	}
	seen := map[string]bool{}
	for i, z := range s.Zooms {
		if err := ValidateVideoZoom(z); err != nil {
			return err
		}
		if seen[z.ID] {
			return zoomErr("zoom id %q twice", "id зума %q дважды", z.ID)
		}
		seen[z.ID] = true
		if i > 0 && s.Zooms[i-1].Out > z.At {
			return deckErr(http409,
				fmt.Sprintf("Zooms %s and %s overlap in time: the camera is one. Move one or shorten it.", s.Zooms[i-1].ID, z.ID),
				fmt.Sprintf("Зумы %s и %s идут одновременно, а камера одна. Сдвинь или укороти один.", s.Zooms[i-1].ID, z.ID))
		}
	}
	return nil
}

// videoZoomKeys are the fields a patch may name; id, author and updatedAt are the store's.
var videoZoomKeys = map[string]bool{"at": true, "out": true, "x": true, "y": true, "zoom": true, "ease": true}

// videoZoomFieldNames are the body's keys that go into a zoom.
var videoZoomFieldNames = []string{"at", "ease", "out", "x", "y", "zoom"}

// mergeZoom lays a patch over a zoom: a key that is absent stays.
func mergeZoom(base VideoZoom, patch map[string]json.RawMessage) (VideoZoom, error) {
	raw, err := json.Marshal(base)
	if err != nil {
		return base, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return base, err
	}
	for k, v := range patch {
		if !videoZoomKeys[k] {
			return base, zoomErr("%s: unknown or fixed field", "%s: неизвестное или неизменяемое поле", k)
		}
		all[k] = v
	}
	merged, err := json.Marshal(all)
	if err != nil {
		return base, err
	}
	dec := json.NewDecoder(bytes.NewReader(merged))
	dec.DisallowUnknownFields()
	var out VideoZoom
	if err := dec.Decode(&out); err != nil {
		return base, zoomErr("The zoom has a wrong value: %v", "В зуме неверное значение: %v", err)
	}
	return out, nil
}

func humanZoomErr(z VideoZoom) error {
	return deckErr(http409,
		fmt.Sprintf("Zoom %q was edited by a person (%s UTC), so it was left as it is. If the person asked for this change, repeat it with force (--force).", z.ID, shortUTC(z.UpdatedAt)),
		fmt.Sprintf("Зум %q правил человек (%s UTC), поэтому он не тронут. Если человек просил именно это — повтори с force (--force).", z.ID, shortUTC(z.UpdatedAt)))
}

func noZoomErr(zid string) error {
	return deckErr(http404, fmt.Sprintf("No zoom %q in the scene", zid), fmt.Sprintf("В сцене нет зума %q", zid))
}

func zoomIndex(list []VideoZoom, zid string) int {
	for i, z := range list {
		if z.ID == zid {
			return i
		}
	}
	return -1
}

func nextZoomID(list []VideoZoom) string {
	for n := 1; ; n++ {
		id := fmt.Sprintf("zoom-%d", n)
		if zoomIndex(list, id) < 0 {
			return id
		}
	}
}

// withScreen reads the scene's meta, lets fn change its screen block (nil: the board's camera), validates, writes and
// answers the scene.
func (l *Library) withScreen(id, ref string, fn func(s *VideoScreen) (*VideoScreen, error)) (VideoScene, error) {
	if err := l.requireVideo(id); err != nil {
		return VideoScene{}, err
	}
	p, err := l.deckPage(id, ref)
	if err != nil {
		return VideoScene{}, err
	}
	videoMetaMu.Lock()
	defer videoMetaMu.Unlock()
	meta, err := l.ReadVideoSceneMeta(id, p.ID)
	if err != nil {
		return VideoScene{}, err
	}
	var cur *VideoScreen
	if meta.Screen != nil {
		cur = &VideoScreen{Zooms: append([]VideoZoom{}, meta.Screen.Zooms...)}
	}
	next, err := fn(cur)
	if err != nil {
		return VideoScene{}, err
	}
	if next != nil {
		if next.Zooms == nil {
			next.Zooms = []VideoZoom{}
		}
		sort.SliceStable(next.Zooms, func(i, j int) bool { return next.Zooms[i].At < next.Zooms[j].At })
	}
	if err := ValidateVideoScreen(next); err != nil {
		return VideoScene{}, err
	}
	meta.Screen = next
	if err := l.writeVideoSceneMeta(id, p.ID, meta); err != nil {
		return VideoScene{}, err
	}
	return l.videoSceneByID(id, p.ID)
}

// AddVideoZoom adds a zoom over the defaults (zoom 1.7, ease 0.7 s, the page's centre); at and out are required. The
// first zoom of a scene turns the board's own camera off: from then on the camera is the scene's zooms.
func (l *Library) AddVideoZoom(id, scene, zid string, patch map[string]json.RawMessage, actor VideoOverlayActor) (VideoScene, string, error) {
	if _, ok := patch["at"]; !ok {
		return VideoScene{}, "", zoomErr("at is expected", "нужен at")
	}
	if _, ok := patch["out"]; !ok {
		return VideoScene{}, "", zoomErr("out is expected", "нужен out")
	}
	var made string
	sc, err := l.withScreen(id, scene, func(s *VideoScreen) (*VideoScreen, error) {
		if s == nil {
			s = &VideoScreen{}
		}
		z, err := mergeZoom(VideoZoom{X: 0.5, Y: 0.5, Zoom: VideoZoomDefault, Ease: VideoZoomEase}, patch)
		if err != nil {
			return nil, err
		}
		if zid == "" {
			zid = nextZoomID(s.Zooms)
		} else if zoomIndex(s.Zooms, zid) >= 0 {
			return nil, deckErr(http409, fmt.Sprintf("Zoom %q already exists", zid), fmt.Sprintf("Зум %q уже есть", zid))
		}
		z.ID, z.Author, z.UpdatedAt = zid, actor, nowRFC3339()
		made = zid
		s.Zooms = append(s.Zooms, z)
		return s, nil
	})
	return sc, made, err
}

// SetVideoZoom changes a zoom; an agent may not change what a person changed last unless force is set.
func (l *Library) SetVideoZoom(id, scene, zid string, patch map[string]json.RawMessage, actor VideoOverlayActor, force bool) (VideoScene, error) {
	return l.withScreen(id, scene, func(s *VideoScreen) (*VideoScreen, error) {
		i := -1
		if s != nil {
			i = zoomIndex(s.Zooms, zid)
		}
		if i < 0 {
			return nil, noZoomErr(zid)
		}
		if actor == VideoAuthorAgent && s.Zooms[i].Author == VideoAuthorHuman && !force {
			return nil, humanZoomErr(s.Zooms[i])
		}
		z, err := mergeZoom(s.Zooms[i], patch)
		if err != nil {
			return nil, err
		}
		z.ID, z.Author, z.UpdatedAt = zid, actor, nowRFC3339()
		s.Zooms[i] = z
		return s, nil
	})
}

// RemoveVideoZoom removes a zoom, by the same rule. The scene keeps its screen block (the camera stays the scene's).
func (l *Library) RemoveVideoZoom(id, scene, zid string, actor VideoOverlayActor, force bool) (VideoScene, error) {
	return l.withScreen(id, scene, func(s *VideoScreen) (*VideoScreen, error) {
		i := -1
		if s != nil {
			i = zoomIndex(s.Zooms, zid)
		}
		if i < 0 {
			return nil, noZoomErr(zid)
		}
		if actor == VideoAuthorAgent && s.Zooms[i].Author == VideoAuthorHuman && !force {
			return nil, humanZoomErr(s.Zooms[i])
		}
		s.Zooms = append(s.Zooms[:i], s.Zooms[i+1:]...)
		return s, nil
	})
}

// ReplaceVideoZooms sets the whole track at once (a person taking the board's automatic zooms as a start). An agent
// may not drop a zoom a person edited unless force is set. Each new zoom is the actor's.
func (l *Library) ReplaceVideoZooms(id, scene string, zooms []VideoZoom, actor VideoOverlayActor, force bool) (VideoScene, error) {
	return l.withScreen(id, scene, func(s *VideoScreen) (*VideoScreen, error) {
		if s != nil && actor == VideoAuthorAgent && !force {
			for _, z := range s.Zooms {
				if z.Author == VideoAuthorHuman {
					return nil, humanZoomErr(z)
				}
			}
		}
		out := &VideoScreen{Zooms: []VideoZoom{}}
		now := nowRFC3339()
		for _, z := range zooms {
			if z.Ease == 0 {
				z.Ease = VideoZoomEase
			}
			if z.ID == "" {
				z.ID = nextZoomID(out.Zooms)
			}
			z.Author, z.UpdatedAt = actor, now
			out.Zooms = append(out.Zooms, z)
		}
		return out, nil
	})
}

// ResetVideoScreen drops the screen block: the camera is the board's own again. An agent may not drop zooms a person
// edited unless force is set.
func (l *Library) ResetVideoScreen(id, scene string, actor VideoOverlayActor, force bool) (VideoScene, error) {
	return l.withScreen(id, scene, func(s *VideoScreen) (*VideoScreen, error) {
		if s != nil && actor == VideoAuthorAgent && !force {
			for _, z := range s.Zooms {
				if z.Author == VideoAuthorHuman {
					return nil, humanZoomErr(z)
				}
			}
		}
		return nil, nil
	})
}

// VideoScreenOf is a scene's screen block; nil: the board's own camera.
func (l *Library) VideoScreenOf(id, scene string) (*VideoScreen, error) {
	if err := l.requireVideo(id); err != nil {
		return nil, err
	}
	p, err := l.deckPage(id, scene)
	if err != nil {
		return nil, err
	}
	meta, err := l.ReadVideoSceneMeta(id, p.ID)
	if err != nil {
		return nil, err
	}
	return meta.Screen, nil
}

// shortUTC is an RFC 3339 time as "2006-01-02 15:04"; a time that does not parse is shown as it is.
func shortUTC(at string) string {
	if t, err := time.Parse(time.RFC3339, at); err == nil {
		return t.UTC().Format("2006-01-02 15:04")
	}
	return at
}
