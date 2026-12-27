package state

import (
	"context"
	"math"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/typist"
)

// Every read-modify-write of a layout holds that workspace's lock; tmux is started and stopped outside it, and the
// layout is read again after, so a slow tmux never holds up another workspace or another write.

const (
	cols, rows = 80, 24
)

func (s *Store) newTab(wsID, paneID, tabID, name string, order float64, cwd string) *jsvalue.Object {
	tab := jsvalue.NewObject("id", tabID, "sessionName", s.cfg.Tmux.SessionName(wsID, paneID, tabID), "name", name, "order", order)
	if cwd != "" {
		tab.Set("cwd", cwd)
	}
	return tab
}

func newPane(paneID string, tab *jsvalue.Object) *jsvalue.Object {
	return jsvalue.NewObject("type", "pane", "id", paneID, "tabs", []any{tab}, "activeTabId", tab.String("id"))
}

// defaultLayout is one pane with one tab, and the tab's tmux session.
func (s *Store) defaultLayout(wsID, cwd, panelType string) (*jsvalue.Object, error) {
	paneID, tabID := "pane-"+s.cfg.NewID(), "tab-"+s.cfg.NewID()
	tab := s.newTab(wsID, paneID, tabID, "", 0, cwd)
	if panelType != "" {
		tab.Set("panelType", panelType)
	}
	if err := s.cfg.Tmux.CreateSession(tab.String("sessionName"), cols, rows, cwd); err != nil {
		return nil, err
	}
	return jsvalue.NewObject("root", newPane(paneID, tab), "activePaneId", paneID, "updatedAt", s.now()), nil
}

// locked runs fn on the workspace's layout under its lock; fn sees nil when there is no layout. A true answer from fn
// stamps and writes the layout.
func (s *Store) locked(wsID string, fn func(layout *jsvalue.Object) bool) (*jsvalue.Object, error) {
	m := s.layoutLock(wsID)
	m.Lock()
	defer m.Unlock()
	layout := s.readLayout(wsID)
	if !fn(layout) || layout == nil {
		return nil, nil
	}
	layout.Set("updatedAt", s.now())
	if err := s.writeLayout(wsID, layout); err != nil {
		return nil, err
	}
	return layout, nil
}

// mutate changes the layout and then brings the workspace's folders in line with its tabs.
func (s *Store) mutate(wsID string, fn func(layout *jsvalue.Object) bool) (*jsvalue.Object, error) {
	layout, err := s.locked(wsID, func(l *jsvalue.Object) bool { return l != nil && fn(l) })
	if layout != nil {
		s.syncWorkspaceDirectories(wsID, layout)
	}
	return layout, err
}

// syncWorkspaceDirectories makes a workspace's folders the distinct folders of its tabs, in tree order.
func (s *Store) syncWorkspaceDirectories(wsID string, layout *jsvalue.Object) {
	var cwds []string
	seen := map[string]bool{}
	for _, t := range allTabs(root(layout)) {
		if c := t.String("cwd"); c != "" && !seen[c] {
			seen[c] = true
			cwds = append(cwds, c)
		}
	}
	if len(cwds) > 0 {
		_ = s.UpdateWorkspaceDirectories(wsID, cwds)
	}
}

func (s *Store) readLocked(wsID string) *jsvalue.Object {
	m := s.layoutLock(wsID)
	m.Lock()
	defer m.Unlock()
	return s.readLayout(wsID)
}

// Layout is a workspace's layout as stored, nil when there is none.
func (s *Store) Layout(wsID string) *jsvalue.Object {
	if !ValidWorkspaceID(wsID) {
		return nil
	}
	return s.readLocked(wsID)
}

// GetLayout is a workspace's layout; a workspace without one gets a default layout and its tmux session first.
func (s *Store) GetLayout(wsID, defaultCwd string) (*jsvalue.Object, error) {
	if !ValidWorkspaceID(wsID) {
		return nil, badRequest("Invalid workspace")
	}
	if existing := s.readLocked(wsID); existing != nil {
		return existing, nil
	}
	created, err := s.defaultLayout(wsID, defaultCwd, "")
	if err != nil {
		return nil, err
	}
	m := s.layoutLock(wsID)
	m.Lock()
	if existing := s.readLayout(wsID); existing != nil {
		m.Unlock()
		s.cfg.Tmux.KillSession(tabsOf(root(created))[0].String("sessionName"))
		return existing, nil
	}
	err = s.writeLayout(wsID, created)
	m.Unlock()
	if err != nil {
		return nil, err
	}
	return created, nil
}

// TabOptions are a new tab's name, folder, panel type and the command typed into its shell.
type TabOptions struct {
	Name, Cwd, PanelType, Command string
	// ID is the tab's id when the caller chose it ahead (NewTabID): a launch line that names its chat needs it before the
	// tab exists. "" makes a new one.
	ID string
	// Meta is the tab's metadata from its first write (the keys MergeMeta knows), so that no reader of the layout sees
	// the tab without it.
	Meta                               *jsvalue.Object
	MetisThreadKey, MetisThreadContext string
}

// NewTabID is an id for a tab yet to be added (TabOptions.ID).
func (s *Store) NewTabID() string { return "tab-" + s.cfg.NewID() }

func maxOrder(tabs []*jsvalue.Object) float64 {
	m := math.Inf(-1)
	for _, t := range tabs {
		n, ok := t.Number("order")
		if !ok {
			return math.NaN()
		}
		m = math.Max(m, n)
	}
	return m
}

// AddTab appends a tab to a pane, starts its session (not for a web browser) and makes it the pane's active tab.
func (s *Store) AddTab(wsID, paneID string, o TabOptions) (*jsvalue.Object, error) {
	gone := notFound("Pane not found")
	if !ValidWorkspaceID(wsID) {
		return nil, gone
	}
	if l := s.readLocked(wsID); l == nil || findPane(root(l), paneID) == nil {
		return nil, gone
	}
	tabID := o.ID
	if tabID == "" {
		tabID = s.NewTabID()
	}
	session := s.cfg.Tmux.SessionName(wsID, paneID, tabID)
	web := o.PanelType == webBrowser
	if !web {
		if err := s.cfg.Tmux.CreateSession(session, cols, rows, o.Cwd); err != nil {
			// A tmux that answered too late may still make the session: no tab will ever name it, so it goes.
			s.cfg.Tmux.KillSession(session)
			return nil, err
		}
		if o.Command != "" {
			if err := typist.Write(context.Background(), s.cfg.Tmux, session, func(context.Context) error { return s.cfg.Tmux.SendKeys(session, o.Command) }); err != nil {
				s.cfg.Tmux.KillSession(session)
				return nil, err
			}
		}
	}
	var tab *jsvalue.Object
	layout, err := s.mutate(wsID, func(l *jsvalue.Object) bool {
		pane := findPane(root(l), paneID)
		if pane == nil {
			return false
		}
		tabs := tabsOf(pane)
		next := float64(0)
		if len(tabs) > 0 {
			next = maxOrder(tabs) + 1
		}
		name := jsvalue.TrimJS(o.Name)
		if name == "" {
			name = defaultTabName(o.PanelType)
		}
		tab = s.newTab(wsID, paneID, tabID, name, next, o.Cwd)
		if o.PanelType != "" {
			tab.Set("panelType", o.PanelType)
		}
		if o.Meta != nil || o.MetisThreadKey != "" {
			meta, changed := MergeMeta(nil, o.Meta)
			if o.MetisThreadKey != "" {
				meta.Set("metisThreadKey", o.MetisThreadKey)
				meta.Set("metisThreadContext", o.MetisThreadContext)
				changed = true
			}
			if changed {
				tab.Set(s.cfg.MetaKey, meta)
			}
		}
		pane.Set("tabs", append(pane.Array("tabs"), tab))
		pane.Set("activeTabId", tabID)
		return true
	})
	if err != nil {
		return nil, err
	}
	if layout == nil {
		if !web {
			s.cfg.Tmux.KillSession(session)
		}
		return nil, gone
	}
	return tab, nil
}

// RemoveTab ends the tab's session, then removes the tab; an emptied pane goes too unless it is the last one.
func (s *Store) RemoveTab(wsID, paneID, tabID string) error {
	gone := notFound("Tab not found")
	if !ValidWorkspaceID(wsID) {
		return gone
	}
	l := s.readLocked(wsID)
	tab, _ := findTab(findPane(root(l), paneID), tabID)
	if l == nil || tab == nil {
		return gone
	}
	if p, _ := tab.Get("panelType"); p != webBrowser {
		s.cfg.Tmux.KillSession(tab.String("sessionName"))
	}
	layout, err := s.mutate(wsID, func(l *jsvalue.Object) bool {
		pane := findPane(root(l), paneID)
		if pane == nil {
			return false
		}
		_, idx := findTab(pane, tabID)
		if idx < 0 {
			return false
		}
		tabs := tabsOf(pane)
		setTabs(pane, append(tabs[:idx:idx], tabs[idx+1:]...))
		if active, _ := pane.Get("activeTabId"); active == tabID {
			pane.Set("activeTabId", firstTabIDOrNull(pane))
		}
		if len(tabsOf(pane)) == 0 && len(panes(root(l))) > 1 {
			removePaneWithFocus(l, paneID)
		}
		renumber(pane)
		return true
	})
	if err != nil {
		return err
	}
	if layout == nil {
		return gone
	}
	return nil
}

// ReconcileTabCwd corrects the stored folder of a tab whose session ended in a folder that no longer exists.
func (s *Store) ReconcileTabCwd(sessionName string) error {
	wsID, paneID, tabID, ok := s.cfg.Tmux.ParseSessionName(sessionName)
	if !ok || !ValidWorkspaceID(wsID) {
		return nil
	}
	_, err := s.locked(wsID, func(l *jsvalue.Object) bool {
		t, _ := findTab(findPane(root(l), paneID), tabID)
		cwd := t.String("cwd")
		if t == nil || cwd == "" {
			return false
		}
		effective := s.cfg.Tmux.ResolveExistingDir(cwd)
		if effective == cwd {
			return false
		}
		t.Set("cwd", effective)
		t.Delete("lastCommand")
		return true
	})
	return err
}
