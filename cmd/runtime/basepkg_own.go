package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/basepkg"
	"github.com/ly-solutions/harnessly/internal/heavy"
)

// The tools the runtime brings itself (internal/basepkg/own.go): on a machine without the root service nobody but the
// person could install Node.js, ripgrep or jq, so the runtime puts the publishers' builds in its own folder.
// RUNTIME_OWN_TOOLS=off leaves it all to the person.

type ownTools struct {
	// one install at a time; mu guards state only, so the page never waits for a download.
	one   sync.Mutex
	mu    sync.Mutex
	state map[string]basepkg.ItemState
}

var ownToolsHere = &ownTools{state: map[string]basepkg.ItemState{}}

func (o *ownTools) set(st basepkg.ItemState) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.state[st.ID] = st
}

func (o *ownTools) get(id string) basepkg.ItemState {
	o.mu.Lock()
	defer o.mu.Unlock()
	if st, ok := o.state[id]; ok {
		return st
	}
	return basepkg.ItemState{ID: id, Status: basepkg.Missing}
}

func ownToolsOn() bool {
	return os.Getenv("RUNTIME_OWN_TOOLS") != "off" && os.Getenv("HARNESSLY_BASEPKG_STATE") == ""
}

func ownOf(dataDir string) basepkg.Own {
	return basepkg.Own{Dir: basepkg.OwnDir(dataDir), System: runtime.GOOS + "/" + runtime.GOARCH, Tools: basepkg.OwnTools,
		Client: basepkg.OwnClient, Free: func() (uint64, error) {
			if free, ok := freeBytes(dataDir); ok {
				return free, nil
			}
			return 0, errors.New("unknown")
		}}
}

// ownToolsOnPath puts the folder last on the runtime's PATH: whatever the machine has itself wins.
func ownToolsOnPath(dataDir string) {
	bin := basepkg.OwnBin(dataDir)
	path := os.Getenv("PATH")
	if slices.Contains(filepath.SplitList(path), bin) {
		return
	}
	_ = os.Setenv("PATH", strings.TrimPrefix(path+string(os.PathListSeparator)+bin, string(os.PathListSeparator)))
}

// lookTool is exec.LookPath that does not take harnessly's own launcher of npm for npm.
func lookTool(name string) (string, error) {
	return basepkg.LookPast(os.Getenv("PATH"), heavy.Marker)(name)
}

// ownStates are the items the runtime brings here, as they stand.
func ownStates(dataDir string) map[string]basepkg.ItemState {
	out := map[string]basepkg.ItemState{}
	if !ownToolsOn() {
		return out
	}
	own := ownOf(dataDir)
	for id := range own.Tools {
		if own.Can(id) {
			out[id] = ownToolsHere.get(id)
		}
	}
	return out
}

// bringOwnTools installs what is missing and not skipped, and renews what an older harnessly brought.
func bringOwnTools(ctx context.Context, dataDir string) {
	if !ownToolsOn() {
		return
	}
	own := ownOf(dataDir)
	for _, it := range basepkg.System() {
		if ctx.Err() != nil {
			return
		}
		if own.Can(it.ID) && !basepkg.ReadInbox(basepkgInbox(dataDir)).Skip[it.ID] {
			_, _ = installOwnTool(ctx, dataDir, it.ID)
		}
	}
}

// installOwnTool brings one item; handled is false when it is not one the runtime can bring here.
func installOwnTool(ctx context.Context, dataDir, id string) (handled bool, err error) {
	own := ownOf(dataDir)
	it, ok := basepkg.ByID(id)
	if !ok || !ownToolsOn() || !own.Can(id) {
		return false, nil
	}
	ownToolsHere.one.Lock()
	defer ownToolsHere.one.Unlock()
	if !own.Old(id) && slices.ContainsFunc(it.Bins, func(b string) bool { _, err := lookTool(b); return err == nil }) {
		return true, nil
	}
	ownToolsHere.set(basepkg.ItemState{ID: id, Status: basepkg.Installing})
	st := own.Install(ctx, id, basepkg.ReadInbox(basepkgInbox(dataDir)).Proxy)
	ownToolsHere.set(st)
	if st.Status != basepkg.OK {
		agent.Log("warn", "own tool not installed", agent.F{K: "id", V: id}, agent.F{K: "status", V: string(st.Status)}, agent.F{K: "error", V: st.Message})
		return true, errors.New(st.Message)
	}
	agent.Log("info", "own tool installed", agent.F{K: "id", V: id}, agent.F{K: "version", V: own.Tools[id].Version})
	return true, nil
}
