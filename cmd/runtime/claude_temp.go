package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/ly-solutions/harnessly/internal/agent"
)

const claudeTempEnv = "CLAUDE_CODE_TMPDIR"

// Claude refuses to start if a different account (often an earlier install as
// root) owns its scratch folder. Never remove, follow or repair that folder.
// Keep the replacement outside the runtime data dir, which app sandboxes hide.
func configureClaudeTemp() {
	if os.Getenv(claudeTempEnv) != "" {
		return
	}
	base, err := claudeTempBase(os.TempDir(), os.Getuid(), os.UserCacheDir)
	if err == nil && base != "" {
		err = os.Setenv(claudeTempEnv, base)
	}
	if err != nil {
		agent.Log("warn", "cannot prepare Claude temporary directory", agent.F{K: "error", V: err.Error()})
	}
}

func claudeTempBase(tmp string, uid int, cacheDir func() (string, error)) (string, error) {
	name := "claude-" + strconv.Itoa(uid)
	st, err := os.Lstat(filepath.Join(tmp, name))
	if os.IsNotExist(err) || (err == nil && st.IsDir() && ownedBy(st, uid) && st.Mode().Perm()&0700 == 0700) {
		return "", nil
	}
	cache, err := cacheDir()
	if err != nil {
		return "", err
	}
	base := filepath.Join(cache, "harnessly-claude-tmp")
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	for _, path := range []string{base, filepath.Join(base, name)} {
		info, err := os.Lstat(path)
		if path != base && os.IsNotExist(err) {
			break // Claude will create its own subdirectory.
		}
		if err != nil {
			return "", err
		}
		if !info.IsDir() || !ownedBy(info, uid) || info.Mode().Perm() != 0700 {
			return "", fmt.Errorf("expected a private directory owned by this user at %s", path)
		}
	}
	return base, nil
}
