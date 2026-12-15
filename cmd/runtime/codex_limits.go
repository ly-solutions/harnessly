package main

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/limits"
	"github.com/ly-solutions/harnessly/internal/providers"
)

// Transcript notifications and the HTTP poller must share the same read-modify-write lock.
var profileCaches sync.Map

func profileCacheFor(dir string) *limits.ProfileCache {
	file := filepath.Join(dir, "provider-limits.json")
	cache, _ := profileCaches.LoadOrStore(file, &limits.ProfileCache{File: file})
	return cache.(*limits.ProfileCache)
}

func (c *core) recordCodexLimits(path string) {
	now := float64(time.Now().UnixMicro()) / 1e6
	data := limits.CodexTranscriptLimits(path, now)
	if data == nil {
		return
	}
	root := filepath.Join(c.cfg.DataDir, "codex-accounts")
	if rel, err := filepath.Rel(root, path); err == nil && filepath.IsLocal(rel) {
		id, _, _ := strings.Cut(rel, string(filepath.Separator))
		profile := codexLoginProfileID(id)
		p, ok := providers.Find(profile)
		if !ok || p.Home == "" || !strings.HasPrefix(filepath.Clean(path), filepath.Join(p.Home, "sessions")+string(filepath.Separator)) {
			return
		}
		_ = profileCacheFor(c.cfg.DataDir).Put(limits.Account{Profile: profile}, data, now)
		return
	}
	if c.limits != nil {
		_, _ = c.limits.Write("codex", data)
	}
}
