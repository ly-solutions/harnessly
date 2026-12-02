package design

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// glb is a binary glTF whose header names its length: whole, or cut short by cut bytes.
func glb(cut int) []byte {
	b := make([]byte, 64)
	copy(b, "glTF")
	binary.LittleEndian.PutUint32(b[4:], 2)
	binary.LittleEndian.PutUint32(b[8:], uint32(len(b)))
	return b[:len(b)-cut]
}

func (r *scene3dRig) cacheDir(t *testing.T) string {
	t.Helper()
	_, _, hash, err := r.l.scene3dTarget("villa")
	if err != nil {
		t.Fatal(err)
	}
	return r.l.scene3dCache("villa", hash)
}

func (r *scene3dRig) putModel(t *testing.T, dir string, model []byte) {
	t.Helper()
	raw, _ := json.Marshal(scene3dTestMeta)
	writeFile(t, filepath.Join(dir, "meta.json"), string(raw))
	writeFile(t, filepath.Join(dir, "model.glb"), string(model))
}

// gate holds the rig's Blender until it is opened; a test's end opens it.
func (r *scene3dRig) gate(t *testing.T) func() {
	t.Helper()
	inner := scene3dBlender
	ch := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(ch) }) }
	scene3dBlender = func(ctx context.Context, run blenderRun, workdir string) (string, string, error) {
		if run.OnRun != nil {
			run.OnRun()
		}
		if run.OnLine != nil {
			run.OnLine("HL_STAGE decimate 1.0")
		}
		<-ch
		return inner(ctx, run, workdir)
	}
	t.Cleanup(open)
	return open
}

func TestScene3DShowsThePreviousModelWhileTheNewOneBuilds(t *testing.T) {
	r := newScene3DRig(t)
	old := r.ready(t).Model.Hash
	open := r.gate(t)
	writeFile(t, r.blend, "BLENDER-v500 fake, edited")
	var st Scene3DState
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		st, _ = r.l.Scene3DStateOf("villa")
		if st.Model.Stage == "decimate" {
			break
		}
	}
	m := st.Model
	if m.Status != Scene3DBuilding || m.Phase != Scene3DExporting || m.Stage != "decimate" || m.Started == 0 {
		t.Fatalf("building: %+v", m)
	}
	if m.Prev == nil || m.Prev.Hash != old || m.Prev.Meta == nil || m.Prev.Status != Scene3DReady {
		t.Fatalf("prev: %+v", m.Prev)
	}
	open()
	if st := r.ready(t); st.Model.Prev != nil || st.Model.Hash == old {
		t.Fatalf("ready: %+v", st.Model)
	}
	log, err := os.ReadFile(filepath.Join(r.cacheDir(t), "export.log"))
	if err != nil || !strings.Contains(string(log), "decimate") || !strings.Contains(string(log), "total") {
		t.Fatalf("export.log: %q %v", log, err)
	}
}

func TestScene3DTakesAFinishedBuildAStoppedRuntimeLeft(t *testing.T) {
	r := newScene3DRig(t)
	dir := r.cacheDir(t)
	r.putModel(t, dir+".tmp-cut", glb(8)) // cut short: never taken
	r.putModel(t, dir+".tmp-whole", glb(0))
	writeFile(t, filepath.Join(dir+".tmp-whole", "scene3d.py"), "# left over")
	st := r.ready(t)
	if n := r.export.Load(); n != 0 {
		t.Fatalf("exported %d times instead of taking the finished build", n)
	}
	if st.Model.Bytes != int64(len(glb(0))) || isRealFile(filepath.Join(dir, "scene3d.py")) {
		t.Fatalf("%+v", st.Model)
	}
}

func TestScene3DCutBuildIsBuiltAgainAndOldLeftoversGo(t *testing.T) {
	r := newScene3DRig(t)
	dir := r.cacheDir(t)
	r.putModel(t, dir+".tmp-cut", glb(8))
	stale := filepath.Join(filepath.Dir(dir), "0123456789abcdef.tmp-old")
	writeFile(t, filepath.Join(stale, "model.glb"), "x")
	long := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(stale, long, long); err != nil {
		t.Fatal(err)
	}
	r.ready(t)
	if n := r.export.Load(); n != 1 {
		t.Fatalf("exported %d times", n)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Error("a temporary folder of three hours ago is still there")
	}
}

func TestScene3DOneExportAcrossRuntimes(t *testing.T) {
	r := newScene3DRig(t)
	dir := r.cacheDir(t)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	// Another runtime of the library holds the model's lock: this one waits instead of starting a second Blender.
	f, err := os.OpenFile(dir+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	var m Scene3DModel
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		m, _ = r.l.Scene3DModelOf("villa")
		if m.Phase == Scene3DWaiting {
			break
		}
	}
	if m.Status != Scene3DBuilding || m.Phase != Scene3DWaiting {
		t.Fatalf("%+v", m)
	}
	r.putModel(t, dir, []byte("glTF"))
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	r.ready(t)
	s3Wg.Wait()
	if n := r.export.Load(); n != 0 {
		t.Fatalf("exported %d times while another runtime built the model", n)
	}
}

func TestStageWriterPassesOutputAndReadsStages(t *testing.T) {
	var out bytes.Buffer
	var got []string
	w := &stageWriter{w: &out, fn: func(s string) { got = append(got, s) }}
	_, _ = w.Write([]byte("Read blend\nHL_STAGE vis"))
	_, _ = w.Write([]byte("ibility 0.2\nnoise\nHL_STAGE gltf 9.5\n"))
	if out.String() != "Read blend\nHL_STAGE visibility 0.2\nnoise\nHL_STAGE gltf 9.5\n" {
		t.Fatalf("%q", out.String())
	}
	if strings.Join(got, "|") != "HL_STAGE visibility 0.2|HL_STAGE gltf 9.5" {
		t.Fatalf("%q", got)
	}
}
