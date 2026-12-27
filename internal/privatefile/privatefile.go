// Package privatefile publishes per-user files without following a pre-existing temporary link.
package privatefile

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// Write replaces a single file in an already opened directory. Concurrent writers
// each close their own private file before publishing its contents.
func Write(root *os.Root, name string, data []byte) error {
	if !filepath.IsLocal(name) || name == "." || name != filepath.Base(name) {
		return os.ErrInvalid
	}
	tmp := ".write-" + rand.Text()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		return errors.Join(err, root.Remove(tmp))
	}
	return nil
}

// Replace writes the file at path, making its folder when there is none: through a temporary file of its own beside it,
// so a reader or a crash never sees half of it.
func Replace(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return Write(root, filepath.Base(path), data)
}

// ReadJSON reads the file at path into v. A missing file leaves v as it was, and so does one that does not parse, which
// is set aside; any other failure is returned: the caller must not write over a file it could not read.
func ReadJSON(path string, v any) error {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !json.Valid(raw) || json.Unmarshal(raw, v) != nil {
		return SetAside(path)
	}
	return nil
}

// SetAside keeps a file that does not parse beside its place, so the next write of a fresh one does not destroy it.
func SetAside(path string) error { return os.Rename(path, path+".broken") }
