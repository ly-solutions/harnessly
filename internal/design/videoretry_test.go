package design

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// silentChrome is a browser on a pipe that answers a video's calls and leaves the captures named in mute unanswered.
type silentChrome struct {
	mu       sync.Mutex
	pipe     *cdpPipe
	mute     map[int]bool
	captures int
	opened   int
	at       string
}

func (c *silentChrome) Close() error { return nil }

func (c *silentChrome) Write(raw []byte) (int, error) {
	var m struct {
		ID     int            `json:"id"`
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	_ = json.Unmarshal(bytes.TrimRight(raw, "\x00"), &m)
	c.mu.Lock()
	defer c.mu.Unlock()
	result := `{}`
	switch m.Method {
	case "Page.navigate":
		c.opened++
		go c.pipe.onMessage([]byte(`{"method":"Page.loadEventFired","sessionId":"s","params":{}}`))
	case "Runtime.evaluate":
		expr, _ := m.Params["expression"].(string)
		if at, ok := strings.CutPrefix(expr, "window.tkVideo.seek("); ok {
			c.at = strings.TrimSuffix(at, ")")
			result = `{"result":{"type":"object","value":{"same":false}}}`
		} else {
			result = `{"result":{"type":"boolean","value":true}}`
		}
	case "Page.captureScreenshot":
		c.captures++
		if c.mute[c.captures] {
			return len(raw), nil
		}
		result = `{"data":"` + base64.StdEncoding.EncodeToString([]byte("frame "+c.at)) + `"}`
	}
	go c.pipe.onMessage(fmt.Appendf(nil, `{"id":%d,"result":%s}`, m.ID, result))
	return len(raw), nil
}

func silentTab(mute ...int) (*silentChrome, *deckTab) {
	c := &silentChrome{mute: map[int]bool{}}
	for _, n := range mute {
		c.mute[n] = true
	}
	c.pipe = &cdpPipe{in: c, nextID: 1, pending: map[int]pendingCall{}, listeners: map[int]func(cdpEvent){}, done: make(chan struct{})}
	return c, &deckTab{s: &deckShooter{br: &browser{cdp: c.pipe}}, session: "s"}
}

// The browser now and then never answers one picture. The scene is opened anew and the same frame is drawn: every frame is
// there once and in order.
func TestVideoFramesDrawASilentFrameAgain(t *testing.T) {
	prev := videoCaptureWait
	videoCaptureWait = 50 * time.Millisecond
	t.Cleanup(func() { videoCaptureWait = prev })
	sc := VideoScene{ID: "s", Path: "S.dc.html", Title: "Second", Dur: 1000}
	run := func(tab *deckTab) (string, error) {
		var got []string
		err := (&Library{}).videoFrames(context.Background(), tab, "clip", sc, VideoLandscape, true, []int64{0, 33, 67}, func(s videoShot) error {
			got = append(got, fmt.Sprintf("%d:%s", s.I, s.Image))
			return nil
		})
		return strings.Join(got, " "), err
	}
	c, tab := silentTab(2)
	got, err := run(tab)
	if err != nil || got != "0:frame 0 1:frame 33 2:frame 67" || c.opened != 2 {
		t.Fatalf("one silent frame: %q, opened %d times, %v", got, c.opened, err)
	}
	c, tab = silentTab(2, 3, 4)
	got, err = run(tab)
	if err == nil || !errors.Is(err, errCDPTimeout) || !strings.Contains(err.Error(), "Second") || !strings.Contains(err.Error(), "Page.captureScreenshot") {
		t.Fatalf("a browser that stays silent is named with its scene: %v", err)
	}
	if got != "0:frame 0" || c.opened != 3 {
		t.Errorf("drew %q, opened %d times", got, c.opened)
	}
}

func TestVideoOffscreenNamesTheCamera(t *testing.T) {
	for loc, want := range map[string]string{"en": "camera", "ru": "камера"} {
		t.Setenv("RUNTIME_LOCALE", loc)
		if msg := videoAuditMsg(VideoCheckOffscreen, 0, ""); !strings.Contains(msg, want) {
			t.Errorf("%s: %q", loc, msg)
		}
	}
}

// guideScene is the whole scene of the motion guide in a language.
func guideScene(t *testing.T, loc string) string {
	t.Helper()
	t.Setenv("RUNTIME_LOCALE", loc)
	text, _ := VideoGuide("motion", "acme-cli")
	from := strings.Index(text, "```html\n<!doctype html>")
	if from < 0 {
		t.Fatalf("%s: the guide has no whole scene", loc)
	}
	board, _, _ := strings.Cut(text[from+len("```html\n"):], "```")
	return board
}

func TestVideoGuideSceneIsWhole(t *testing.T) {
	for _, loc := range []string{"en", "ru"} {
		board := guideScene(t, loc)
		for _, want := range []string{`src="./support.js"`, "/__lib/motion/gsap.min.js", "tkVideo.motion(", "<x-dc>", "<helmet>", "<main", "</html>"} {
			if !strings.Contains(board, want) {
				t.Errorf("%s: the scene lacks %q", loc, want)
			}
		}
		if issues := videoLintSource("s", board); len(issues) != 0 {
			t.Errorf("%s: %+v", loc, issues)
		}
	}
}

// The guide's scene, copied as it is, passes the whole check in both formats.
func TestVideoGuideSceneInChrome(t *testing.T) {
	g := newShootRig(t)
	root := g.l.ArtifactDir(g.id)
	writeFile(t, filepath.Join(root, ProjectDirname, "deck-theme.css"), `:root{--deck-bg:#fff;--deck-ink:#17161a;--deck-acc:#2f6bff;--deck-font:sans-serif}`)
	scenes := []VideoScene{}
	for _, loc := range []string{"en", "ru"} {
		writeFile(t, filepath.Join(root, ProjectDirname, loc+".dc.html"), guideScene(t, loc))
		scenes = append(scenes, VideoScene{ID: loc, Path: loc + ".dc.html", Title: loc, Dur: 6000, Transition: VideoTransition{Kind: VideoTransitionNone}})
	}
	swapVideoEngine(t, scenes)
	issues, err := g.l.VideoCheck(context.Background(), g.id, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range issues {
		block := ""
		if i.Block != nil {
			block = *i.Block
		}
		t.Errorf("%s %s %s %s", i.Scene, i.Code, block, i.Msg)
	}
}
