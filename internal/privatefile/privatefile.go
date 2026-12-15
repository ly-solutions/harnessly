// Package privatefile publishes per-user files without following a pre-existing temporary link.
package privatefile

import (
	"crypto/rand"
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
