package main

import (
	"path/filepath"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/desktoporigin"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// desktopMarker marks a chat's session with the Harnessly Desktop the person's prompt came from (send.desktop), under
// <data>/chat-desktop, where the chat's hooks read it (internal/desktoporigin).
func desktopMarker(dataDir string) func(string, *wire.DesktopOrigin) {
	dir := filepath.Join(dataDir, desktoporigin.Dir)
	return func(session string, o *wire.DesktopOrigin) {
		var origin *desktoporigin.Origin
		if o != nil {
			origin = &desktoporigin.Origin{Device: o.Device, Computer: o.Computer}
		}
		if err := desktoporigin.Mark(dir, session, origin); err != nil {
			agent.Log("warn", "desktop origin not marked", agent.F{K: "err", V: err.Error()})
		}
	}
}
