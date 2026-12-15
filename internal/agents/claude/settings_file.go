package claude

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/privatefile"
)

func readSettingsFile(path string) ([]byte, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(filepath.Base(path))
}

func publishSettings(path string, body []byte) (string, error) {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	defer root.Close()
	name := filepath.Base(path)
	if st, err := root.Lstat(name); err == nil && st.Mode().IsRegular() && st.Mode().Perm() == 0600 && st.Size() == int64(len(body)) {
		if have, err := root.ReadFile(name); err == nil && bytes.Equal(have, body) {
			return path, nil
		}
	}
	if err := privatefile.Write(root, name, body); err != nil {
		return "", err
	}
	return path, nil
}
