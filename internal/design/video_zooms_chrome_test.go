package design

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The zooms of a scene's meta drive tkScreen's camera: the frame at a time is the same whatever the order of
// the seeks, a zoom shows its area close, and a change of the scene's zooms (the player's drag) redraws the camera.
func TestScreenCameraFollowsTheScenesZooms(t *testing.T) {
	g := newScreenRig(t)
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("no ffmpeg")
	}
	// a stand-in for a recording: 3 s of a 640x360 page whose left half is black and right half white, and its log
	dir := filepath.Join(g.l.ProjectDir(g.id), "records")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(ffmpeg, "-v", "error", "-f", "lavfi", "-i", "color=c=white:s=640x360:r=30:d=3", "-vf", "drawbox=x=0:y=0:w=320:h=360:color=black:t=fill",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-preset", "ultrafast", filepath.Join(dir, "zm.mp4"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	cx, cy := 600.0, 330.0
	lg := RecordLog{V: 1, Name: "zm", Video: "zm.mp4", FPS: 30, Frames: 90, DurMs: 3000, Width: 640, Height: 360, Viewport: [2]int{640, 360},
		Scale: 1, Theme: "light", Events: []RecordEvent{{T: 1500, Type: "click", X: &cx, Y: &cy}}, Cursor: [][3]float64{}}
	raw, _ := json.Marshal(lg)
	writeFile(t, filepath.Join(dir, "zm.json"), string(raw))
	board := `<!doctype html><html><head><meta charset="utf-8"><link rel="stylesheet" href="deck-theme.css"></head>
<body style="margin:0"><main style="width:100vw;height:100vh"><div id="box" style="width:100%;height:100%"></div></main>
<script src="/__lib/motion/screen.js"></script>
<script>tkScreen(document.getElementById('box'), {src: 'records/zm.mp4', log: 'records/zm.json', frame: 'none', cursor: false, intro: false, ring: false});</script>
</body></html>`
	pid := ULID(1_700_000_000_901, [10]byte{8})
	writeFile(t, filepath.Join(g.l.ProjectDir(g.id), "Zoom.html"), board)
	writeFile(t, filepath.Join(g.l.ArtifactDir(g.id), MetaDirname, MetaPagesDirname, pid+".json"),
		`{"id":"`+pid+`","title":"Zoom","file":"Zoom.html","w":1920,"h":1080,"order":9}`)
	// one zoom: from 0.4 s, fully in by 0.6 s, out at 2 s, onto the black half's centre, four times close
	scene := VideoScene{ID: pid, Path: "Zoom.html", Title: "Zoom", Dur: 3000, Transition: VideoTransition{Kind: VideoTransitionNone},
		Screen: &VideoScreen{Zooms: []VideoZoom{{ID: "zoom-1", At: 400, Out: 2000, X: 0.25, Y: 0.5, Zoom: 4, Ease: 200, Author: VideoAuthorHuman}}}}

	s, err := g.l.newVideoShooter(g.id)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	tab, release, err := s.videoTab(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := tab.videoOpen(g.id, scene, VideoLandscape, true); err != nil {
		t.Fatal(err)
	}
	// how dark the canvas's right edge is (0 white .. 255 black): with the whole page it is the white half, with the
	// camera on the black half's centre it is black
	dark := func(ms int) int {
		v, err := tab.eval(fmt.Sprintf(`(async () => {
  await window.tkVideo.seek(%d);
  const c = document.querySelector('canvas'), d = c.getContext('2d').getImageData(c.width - 4, c.height >> 1, 1, 1).data;
  return 255 - d[0];
})()`, ms))
		if err != nil {
			t.Fatal(err)
		}
		return int(v.(float64))
	}
	for _, ms := range []int{1000, 100, 2700, 1000, 100, 1500} {
		got := dark(ms)
		in := ms >= 600 && ms <= 2000
		if in && got < 200 {
			t.Errorf("%d ms: the camera is not on the area (dark %d)", ms, got)
		}
		if !in && got > 60 {
			t.Errorf("%d ms: the camera is not on the whole page (dark %d)", ms, got)
		}
	}
	// the player drops the zoom: the camera is the scene's, now with no zooms, so the whole page
	if _, err := tab.eval(`window.tkVideo.scene({transition: {kind: 'none', ms: 0}, overlays: [], screen: {zooms: []}})`); err != nil {
		t.Fatal(err)
	}
	if got := dark(1000); got > 60 {
		t.Errorf("after the change the camera is still close (dark %d)", got)
	}
}
