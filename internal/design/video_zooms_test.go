package design

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

func TestVideoZoomValidation(t *testing.T) {
	ok := VideoZoom{ID: "zoom-1", At: 1000, Out: 3000, X: 0.4, Y: 0.6, Zoom: 2, Ease: 700, Author: VideoAuthorAgent}
	if err := ValidateVideoZoom(ok); err != nil {
		t.Fatalf("a good zoom: %v", err)
	}
	cases := map[string]func(*VideoZoom){
		"id":     func(z *VideoZoom) { z.ID = "Zoom 1" },
		"at":     func(z *VideoZoom) { z.At = -1 },
		"short":  func(z *VideoZoom) { z.Out = z.At + 100 },
		"x":      func(z *VideoZoom) { z.X = 1.5 },
		"near":   func(z *VideoZoom) { z.Zoom = 1 },
		"far":    func(z *VideoZoom) { z.Zoom = 5 },
		"ease":   func(z *VideoZoom) { z.Ease = 5000 },
		"author": func(z *VideoZoom) { z.Author = "robot" },
	}
	for name, mutate := range cases {
		z := ok
		mutate(&z)
		if err := ValidateVideoZoom(z); err == nil {
			t.Errorf("%s: a bad zoom passed", name)
		}
	}
	second := ok
	second.ID, second.At, second.Out = "zoom-2", 2500, 4000
	var de *DeckError
	if err := ValidateVideoScreen(&VideoScreen{Zooms: []VideoZoom{ok, second}}); !errors.As(err, &de) || de.Status != http409 {
		t.Fatalf("overlapping zooms: %v", err)
	}
	second.At = 3000
	if err := ValidateVideoScreen(&VideoScreen{Zooms: []VideoZoom{ok, second}}); err != nil {
		t.Fatalf("zooms end to end: %v", err)
	}
}

func TestVideoZoomStoreHumanWins(t *testing.T) {
	v := newVideoRig(t)
	pid := v.pages[0].ID
	sc, err := v.l.videoSceneByID("admin", pid)
	if err != nil || sc.Screen != nil {
		t.Fatalf("a new scene has the board's camera: %+v %v", sc.Screen, err)
	}
	if _, _, err := v.l.AddVideoZoom("admin", pid, "", map[string]json.RawMessage{"at": raw(`1000`)}, VideoAuthorAgent); err == nil {
		t.Fatal("a zoom without out was added")
	}
	sc, id, err := v.l.AddVideoZoom("admin", pid, "", map[string]json.RawMessage{"at": raw(`1000`), "out": raw(`2500`), "x": raw(`0.7`)}, VideoAuthorAgent)
	if err != nil || id != "zoom-1" || sc.Screen == nil || len(sc.Screen.Zooms) != 1 {
		t.Fatalf("add: %s %+v %v", id, sc.Screen, err)
	}
	if z := sc.Screen.Zooms[0]; z.Zoom != VideoZoomDefault || z.Ease != VideoZoomEase || z.Y != 0.5 || z.X != 0.7 {
		t.Fatalf("defaults: %+v", z)
	}
	// A second zoom over the first is refused: the camera is one.
	if _, _, err := v.l.AddVideoZoom("admin", pid, "", map[string]json.RawMessage{"at": raw(`2000`), "out": raw(`4000`)}, VideoAuthorAgent); err == nil {
		t.Fatal("an overlapping zoom was added")
	}
	// A person moves it: it is theirs, and the agent may not change or drop it without force.
	if _, err := v.l.SetVideoZoom("admin", pid, id, map[string]json.RawMessage{"zoom": raw(`2.4`)}, VideoAuthorHuman, false); err != nil {
		t.Fatal(err)
	}
	var de *DeckError
	if _, err := v.l.SetVideoZoom("admin", pid, id, map[string]json.RawMessage{"zoom": raw(`1.5`)}, VideoAuthorAgent, false); !errors.As(err, &de) || de.Status != http409 {
		t.Fatalf("the agent changed a person's zoom: %v", err)
	}
	if _, err := v.l.ResetVideoScreen("admin", pid, VideoAuthorAgent, false); err == nil {
		t.Fatal("the agent dropped a person's zooms")
	}
	if _, err := v.l.SetVideoZoom("admin", pid, id, map[string]json.RawMessage{"author": raw(`"agent"`)}, VideoAuthorHuman, false); err == nil {
		t.Fatal("the author was set by hand")
	}
	sc, err = v.l.SetVideoZoom("admin", pid, id, map[string]json.RawMessage{"zoom": raw(`1.5`)}, VideoAuthorAgent, true)
	if err != nil || sc.Screen.Zooms[0].Zoom != 1.5 || sc.Screen.Zooms[0].Author != VideoAuthorAgent {
		t.Fatalf("forced: %+v %v", sc.Screen, err)
	}
	// Removing the last zoom keeps the scene's camera (on the whole page); reset gives the board's back and the meta
	// file goes when nothing else is set.
	sc, err = v.l.RemoveVideoZoom("admin", pid, id, VideoAuthorAgent, false)
	if err != nil || sc.Screen == nil || len(sc.Screen.Zooms) != 0 {
		t.Fatalf("remove: %+v %v", sc.Screen, err)
	}
	sc, err = v.l.ResetVideoScreen("admin", pid, VideoAuthorAgent, false)
	if err != nil || sc.Screen != nil {
		t.Fatalf("reset: %+v %v", sc.Screen, err)
	}
	if exists(v.l.sceneMetaFile("admin", pid)) {
		t.Fatal("an empty meta file stayed")
	}
}

func TestVideoZoomReplaceAndCacheKey(t *testing.T) {
	v := newVideoRig(t)
	a, b := v.pages[0].ID, v.pages[1].ID
	st, _ := v.l.ReadVideoSettings("admin")
	keys := func() (string, string) {
		scenes, err := v.l.VideoScenes("admin", st)
		if err != nil {
			t.Fatal(err)
		}
		var ka, kb string
		for _, sc := range scenes {
			switch sc.ID {
			case a:
				ka = sc.Keys[VideoLandscape]
			case b:
				kb = sc.Keys[VideoLandscape]
			}
		}
		return ka, kb
	}
	ka0, kb0 := keys()
	sc, err := v.l.ReplaceVideoZooms("admin", a, []VideoZoom{
		{At: 3000, Out: 4000, X: 0.2, Y: 0.2, Zoom: 2},
		{At: 500, Out: 2000, X: 0.5, Y: 0.5, Zoom: 1.6},
	}, VideoAuthorHuman, false)
	if err != nil {
		t.Fatal(err)
	}
	zs := sc.Screen.Zooms
	if len(zs) != 2 || zs[0].At != 500 || zs[0].ID == zs[1].ID || zs[1].Ease != VideoZoomEase || zs[0].Author != VideoAuthorHuman {
		t.Fatalf("replace: %+v", zs)
	}
	if ka1, kb1 := keys(); ka1 == ka0 || kb1 != kb0 {
		t.Fatal("the zooms change only their scene's key")
	}
	if cfg := videoSceneConfig(sc); !strings.Contains(cfg, `screen: {"zooms":[`) {
		t.Fatalf("the runtime is not told the zooms: %s", cfg)
	}
	sb, _ := v.l.videoSceneByID("admin", b)
	if cfg := videoSceneConfig(sb); !strings.HasSuffix(cfg, "screen: null}") {
		t.Fatalf("a scene on the board's camera: %s", cfg)
	}
}

func TestVideoZoomToolsAndRoutes(t *testing.T) {
	v := newVideoRig(t)
	pid := v.pages[0].ID
	tools := VideoTools{L: v.l, Project: "admin"}
	for _, n := range []string{"sinopia_screen_list", "sinopia_screen_add", "sinopia_screen_set", "sinopia_screen_remove", "sinopia_screen_reset"} {
		if !tools.Has(n) {
			t.Errorf("no tool %s", n)
		}
	}
	res := tools.Call(context.Background(), "sinopia_screen_list", mustParse(t, `{"scene":"`+pid+`"}`))
	if toolFailed(res) || !strings.Contains(toolText(res), "board's own") {
		t.Fatalf("list on the board's camera: %v", res)
	}
	// The agent adds in seconds; the person's route changes it; the agent is refused without force.
	res = tools.Call(context.Background(), "sinopia_screen_add", mustParse(t, `{"scene":"`+pid+`","at":1.2,"out":2.5,"x":0.8,"y":0.1,"zoom":2.2}`))
	if toolFailed(res) {
		t.Fatalf("add: %v", res)
	}
	s, _ := v.l.VideoScreenOf("admin", pid)
	if s == nil || len(s.Zooms) != 1 || s.Zooms[0].At != 1200 || s.Zooms[0].Out != 2500 || s.Zooms[0].Zoom != 2.2 {
		t.Fatalf("seconds became ms: %+v", s)
	}
	out, err := v.l.videoScreenOp("admin", mustParse(t, `{"page":"`+pid+`","action":"set","id":"zoom-1","x":0.3}`), VideoAuthorHuman)
	if err != nil || out.Zoom == nil || out.Zoom.Author != VideoAuthorHuman || out.Zoom.X != 0.3 {
		t.Fatalf("route set: %+v %v", out, err)
	}
	if res = tools.Call(context.Background(), "sinopia_screen_set", mustParse(t, `{"scene":"`+pid+`","id":"zoom-1","x":0.9}`)); !toolFailed(res) {
		t.Fatal("the tool changed a person's zoom without force")
	}
	if res = tools.Call(context.Background(), "sinopia_screen_set", mustParse(t, `{"scene":"`+pid+`","id":"zoom-1","x":0.9,"force":true}`)); toolFailed(res) {
		t.Fatalf("forced: %v", res)
	}
	out, err = v.l.videoScreenOp("admin", mustParse(t, `{"page":"`+pid+`","action":"replace","zooms":[{"at":0,"out":900,"x":0.5,"y":0.5,"zoom":1.4}]}`), VideoAuthorHuman)
	if err != nil || out.Screen == nil || len(out.Screen.Zooms) != 1 || out.Screen.Zooms[0].Out != 900 {
		t.Fatalf("route replace: %+v %v", out, err)
	}
	if res = tools.Call(context.Background(), "sinopia_screen_reset", mustParse(t, `{"scene":"`+pid+`"}`)); !toolFailed(res) {
		t.Fatal("the tool dropped a person's zooms without force")
	}
}

// toolText is a tool result's text, as the agent reads it.
func toolText(res *jsvalue.Object) string {
	return string(jsvalue.Stringify(res, ""))
}
