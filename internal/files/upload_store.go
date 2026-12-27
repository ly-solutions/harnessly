package files

import (
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// Attachments people uploaded into a conversation under the uploads folder, <workspace>/<tab>/<name>, removed a day later.

const uploadTTL = 24 * time.Hour

// Uploads is the uploads folder.
type Uploads struct {
	Dir string
}

// Cleanup is what a clean-up removed: files and their bytes.
type Cleanup struct {
	Deleted    int
	FreedBytes int64
}

// Clean removes the uploads older than a day, or all of them, then the folders it emptied. Only files at
// <workspace>/<tab>/<file> are looked at, as before; a file of no bytes is removed but not counted, as before. Unlike
// before, links are never followed: a linked folder is not entered and a linked file not removed.
func (u *Uploads) Clean(all bool) Cleanup {
	var out Cleanup
	cutoff := float64(time.Now().UnixMilli()) - float64(uploadTTL.Milliseconds())
	for _, ws := range realDirs(u.Dir) {
		wsPath := filepath.Join(u.Dir, ws)
		for _, tab := range realDirs(wsPath) {
			tabPath := filepath.Join(wsPath, tab)
			entries, _ := os.ReadDir(tabPath)
			for _, e := range entries {
				p := filepath.Join(tabPath, e.Name())
				st, err := os.Lstat(p)
				if err != nil || !st.Mode().IsRegular() {
					continue
				}
				if !all && float64(st.ModTime().UnixNano())/1e6 >= cutoff {
					continue
				}
				if os.Remove(p) == nil && st.Size() > 0 {
					out.Deleted++
					out.FreedBytes += st.Size()
				}
			}
			removeIfEmpty(tabPath)
		}
		removeIfEmpty(wsPath)
	}
	return out
}

// realDirs are the folders in dir that are folders themselves, not links to one.
func realDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.Type()&os.ModeSymlink == 0 && e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func removeIfEmpty(dir string) {
	if entries, err := os.ReadDir(dir); err == nil && len(entries) == 0 {
		_ = syscall.Rmdir(dir)
	}
}
