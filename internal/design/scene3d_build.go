package design

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The model's build across runtimes. A library is shared by the runtimes of a machine, so a build is guarded by
// a lock file beside its cache folder: one Blender per model, the others wait for its result. A build that a stopped runtime
// left finished in its temporary folder is taken as it is, and while a model builds the viewer shows the last ready one.

// scene3dStaleTmp is the age after which a temporary build folder nobody finished is removed.
const scene3dStaleTmp = 2 * time.Hour

// scene3dExportOnce exports the model unless another runtime does it now or did it already.
func (l *Library) scene3dExportOnce(blend, dir string, j *s3Job) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	unlock, err := scene3dLock(dir+".lock", func() { j.set(Scene3DWaiting, "") })
	if err != nil {
		return err
	}
	defer unlock()
	if _, ok := scene3dReadyIn(dir, ""); ok {
		return nil // the other runtime built it while this one waited
	}
	if scene3dAdopt(dir) {
		return nil
	}
	j.set(Scene3DQueued, "")
	scene3dDropStale(filepath.Dir(dir), filepath.Base(dir))
	return l.scene3dExport(blend, dir, j)
}

// scene3dLock takes an exclusive lock on the file; when another process holds it, waiting is called and the lock is
// waited for.
func scene3dLock(file string, waiting func()) (func(), error) {
	f, err := os.OpenFile(file, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, err
		}
		waiting()
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
			f.Close()
			return nil, err
		}
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

// scene3dAdopt moves a complete build of this model out of a temporary folder a stopped runtime left, and answers whether
// the cache folder has the model now. The exporter writes meta.json first and the glTF last, in one go; a glTF whose header
// names its own length whole is complete.
func scene3dAdopt(dir string) bool {
	tmps, _ := filepath.Glob(dir + ".tmp-*")
	for _, tmp := range tmps {
		if !glbComplete(filepath.Join(tmp, "model.glb")) || readScene3DMeta(tmp) == nil {
			continue
		}
		for _, n := range []string{"scene3d.py", "scene.blend"} {
			_ = os.Remove(filepath.Join(tmp, n))
		}
		if os.Rename(tmp, dir) == nil {
			s3Reg.Lock()
			s3Touch()
			s3Reg.Unlock()
			return true
		}
		if isRealFile(filepath.Join(dir, "model.glb")) {
			return true
		}
	}
	return false
}

// glbComplete: a binary glTF whose file is as long as its header says.
func glbComplete(file string) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	var h [12]byte
	if _, err := io.ReadFull(f, h[:]); err != nil || !bytes.Equal(h[:4], []byte("glTF")) {
		return false
	}
	st, err := f.Stat()
	return err == nil && int64(binary.LittleEndian.Uint32(h[8:])) == st.Size()
}

// ---- the last ready model

type s3PrevEntry struct {
	mtime int64
	m     *Scene3DModel
}

var s3PrevCache sync.Map // cache folder -> s3PrevEntry

// scene3dPrev is the newest complete model of the scene other than hash, nil when there is none.
func (l *Library) scene3dPrev(id, hash string) *Scene3DModel {
	root := l.deckFile(id, Scene3DCacheDir)
	names, _ := readNames(root)
	type cand struct {
		n string
		t time.Time
	}
	var cs []cand
	for _, n := range names {
		if n == hash || !hashRe.MatchString(n) {
			continue
		}
		if st, err := os.Stat(filepath.Join(root, n, "model.glb")); err == nil {
			cs = append(cs, cand{n, st.ModTime()})
		}
	}
	sort.Slice(cs, func(a, b int) bool { return cs[a].t.After(cs[b].t) })
	for _, c := range cs {
		dir := filepath.Join(root, c.n)
		if v, ok := s3PrevCache.Load(dir); ok && v.(s3PrevEntry).mtime == c.t.UnixNano() {
			return v.(s3PrevEntry).m
		}
		if m, ok := scene3dReadyIn(dir, c.n); ok {
			s3PrevCache.Store(dir, s3PrevEntry{c.t.UnixNano(), &m})
			return &m
		}
	}
	return nil
}

// scene3dDropStale removes the temporary build folders and lock files of the scene's cache older than scene3dStaleTmp,
// except the current model's lock.
func scene3dDropStale(root, keep string) {
	names, _ := readNames(root)
	for _, n := range names {
		tmp := strings.Contains(n, ".tmp-")
		lock := strings.HasSuffix(n, ".lock") && n != keep+".lock"
		if !tmp && !lock {
			continue
		}
		p := filepath.Join(root, n)
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > scene3dStaleTmp {
			_ = os.RemoveAll(p)
		}
	}
}

// ---- the job's progress

func (j *s3Job) set(phase, stage string) {
	s3Reg.Lock()
	defer s3Reg.Unlock()
	j.phase = phase
	if stage != "" || phase != Scene3DExporting {
		j.stage = stage
	}
	if phase == Scene3DExporting {
		j.ran = time.Now()
		j.marks = append(j.marks[:0], s3Mark{stage, 0})
	}
	s3Touch()
}

// stageLine takes an exporter's "HL_STAGE name seconds" line.
func (j *s3Job) stageLine(line string) {
	f := strings.Fields(line)
	if len(f) < 2 || f[0] != "HL_STAGE" {
		return
	}
	s3Reg.Lock()
	defer s3Reg.Unlock()
	j.stage = f[1]
	j.marks = append(j.marks, s3Mark{f[1], time.Since(j.ran)})
	s3Touch()
}

// timings is the build's stages with their durations, for export.log beside the model.
func (j *s3Job) timings() string {
	s3Reg.Lock()
	defer s3Reg.Unlock()
	var b strings.Builder
	for i, m := range j.marks {
		end := time.Since(j.ran)
		if i+1 < len(j.marks) {
			end = j.marks[i+1].at
		}
		fmt.Fprintf(&b, "%-10s %6.1fs\n", m.stage, (end - m.at).Seconds())
	}
	fmt.Fprintf(&b, "%-10s %6.1fs\n", "total", time.Since(j.ran).Seconds())
	return b.String()
}

type s3Mark struct {
	stage string
	at    time.Duration
}

// stageWriter passes Blender's output on and calls fn with each HL_STAGE line.
type stageWriter struct {
	w    io.Writer
	fn   func(string)
	line []byte
}

func (s *stageWriter) Write(p []byte) (int, error) {
	if s.fn != nil {
		for _, c := range p {
			if c != '\n' {
				if len(s.line) < 512 {
					s.line = append(s.line, c)
				}
				continue
			}
			if bytes.HasPrefix(s.line, []byte("HL_STAGE ")) {
				s.fn(string(s.line))
			}
			s.line = s.line[:0]
		}
	}
	return s.w.Write(p)
}
