package main

import (
	"os"
	"path/filepath"
	"sync"

	"github.com/ly-solutions/harnessly/internal/state"
	"github.com/ly-solutions/harnessly/internal/status"
)

type layoutFileStamp struct {
	modTime int64
	size    int64
}

type cachedWorkspaceTabs struct {
	stamp layoutFileStamp
	tabs  []status.Tab
	cwds  []string
	byID  map[string]int
}

// layoutTabsCache keeps the parsed status.Tab list and O(1) tabID index for each workspace's layout.json,
// verified against the file's (modTime, size) and invalidated on Store writes so large layouts are not
// re-parsed from disk under Store.readLocked on every FindTab or status poll.
type layoutTabsCache struct {
	dataDir string
	store   *state.Store

	mu      sync.RWMutex
	entries map[string]*cachedWorkspaceTabs
	gens    map[string]uint64

	loadMu sync.Mutex
	wsMu   map[string]*sync.Mutex
}

func newLayoutTabsCache(dataDir string, store *state.Store) *layoutTabsCache {
	return &layoutTabsCache{
		dataDir: dataDir,
		store:   store,
		entries: map[string]*cachedWorkspaceTabs{},
		gens:    map[string]uint64{},
		wsMu:    map[string]*sync.Mutex{},
	}
}

func (c *layoutTabsCache) invalidate(wsID string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	delete(c.entries, wsID)
	c.gens[wsID]++
	c.mu.Unlock()
}

func (c *layoutTabsCache) wsLock(wsID string) *sync.Mutex {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	m := c.wsMu[wsID]
	if m == nil {
		m = &sync.Mutex{}
		c.wsMu[wsID] = m
	}
	return m
}

func (c *layoutTabsCache) stat(wsID string) (layoutFileStamp, bool) {
	if !state.ValidWorkspaceID(wsID) {
		return layoutFileStamp{}, false
	}
	fi, err := os.Stat(filepath.Join(c.dataDir, "workspaces", wsID, "layout.json"))
	if err != nil {
		return layoutFileStamp{}, false
	}
	return layoutFileStamp{modTime: fi.ModTime().UnixNano(), size: fi.Size()}, true
}

func (c *layoutTabsCache) get(wsID string) (*cachedWorkspaceTabs, bool) {
	if c == nil || c.store == nil {
		return nil, false
	}
	stamp, ok := c.stat(wsID)
	if !ok {
		c.invalidate(wsID)
		return nil, false
	}
	c.mu.RLock()
	e := c.entries[wsID]
	c.mu.RUnlock()
	if e != nil && e.stamp == stamp {
		return e, true
	}

	lm := c.wsLock(wsID)
	lm.Lock()
	defer lm.Unlock()

	stamp, ok = c.stat(wsID)
	if !ok {
		c.invalidate(wsID)
		return nil, false
	}
	c.mu.RLock()
	e = c.entries[wsID]
	gen := c.gens[wsID]
	c.mu.RUnlock()
	if e != nil && e.stamp == stamp {
		return e, true
	}

	layout := c.store.Layout(wsID)
	if layout == nil {
		c.invalidate(wsID)
		return nil, false
	}
	rawTabs := state.AllTabs(layout)
	entry := &cachedWorkspaceTabs{
		stamp: stamp,
		tabs:  make([]status.Tab, len(rawTabs)),
		cwds:  make([]string, len(rawTabs)),
		byID:  make(map[string]int, len(rawTabs)),
	}
	for i, t := range rawTabs {
		st := status.TabFromLayout(t)
		entry.tabs[i] = st
		entry.cwds[i] = t.String("cwd")
		if st.ID != "" {
			if _, exists := entry.byID[st.ID]; !exists {
				entry.byID[st.ID] = i
			}
		}
	}
	c.mu.Lock()
	if c.gens[wsID] == gen {
		c.entries[wsID] = entry
	}
	c.mu.Unlock()
	return entry, true
}

func cloneStatusTab(t status.Tab) status.Tab {
	if t.Agent.AgentState != nil {
		st := *t.Agent.AgentState
		t.Agent.AgentState = &st
	}
	return t
}

func (c *layoutTabsCache) Tabs(wsID string) ([]status.Tab, bool) {
	e, ok := c.get(wsID)
	if !ok {
		return nil, false
	}
	out := make([]status.Tab, len(e.tabs))
	for i, t := range e.tabs {
		out[i] = cloneStatusTab(t)
	}
	return out, true
}

func (c *layoutTabsCache) FindTab(wsID, tabID string) (status.Tab, string, bool) {
	e, ok := c.get(wsID)
	if !ok {
		return status.Tab{}, "", false
	}
	idx, ok := e.byID[tabID]
	if !ok {
		return status.Tab{}, "", false
	}
	return cloneStatusTab(e.tabs[idx]), e.cwds[idx], true
}
