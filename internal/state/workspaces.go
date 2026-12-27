package state

import (
	"os"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jscompat"
	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

const workspaceNamePrefix = "Workspace "

func workspacesOf(data *jsvalue.Object) []*jsvalue.Object {
	var out []*jsvalue.Object
	for _, w := range data.Array("workspaces") {
		if o, ok := w.(*jsvalue.Object); ok {
			out = append(out, o)
		}
	}
	return out
}

func setObjects(data *jsvalue.Object, key string, list []*jsvalue.Object) {
	arr := make([]any, len(list))
	for i, o := range list {
		arr[i] = o
	}
	data.Set(key, arr)
}

func groupsOf(data *jsvalue.Object) []*jsvalue.Object {
	var out []*jsvalue.Object
	for _, g := range data.Array("groups") {
		if o, ok := g.(*jsvalue.Object); ok {
			out = append(out, o)
		}
	}
	return out
}

// normalizeWorkspaces reads older shapes as the current one: a single folder, an order field, a group that is gone.
// False when the document is not a workspace list at all.
func normalizeWorkspaces(data *jsvalue.Object) bool {
	v, _ := data.Get("workspaces")
	list, ok := v.([]any)
	if !ok {
		return false
	}
	for _, w := range list {
		ws, ok := w.(*jsvalue.Object)
		if !ok {
			return false
		}
		dirs, _ := ws.Get("directories")
		if legacy, _ := ws.Get("directory"); !jsvalue.Truthy(dirs) && jsvalue.Truthy(legacy) {
			ws.Set("directories", []any{legacy})
			ws.Delete("directory")
		}
		ws.Delete("order")
	}
	if g, _ := data.Get("groups"); g == nil {
		data.Set("groups", []any{})
	} else if _, isArr := g.([]any); !isArr {
		data.Set("groups", []any{})
	}
	valid := map[any]bool{}
	for _, g := range data.Array("groups") {
		o, ok := g.(*jsvalue.Object)
		if !ok {
			if g == nil {
				return false
			}
			continue
		}
		o.Delete("order")
		id, _ := o.Get("id")
		if comparable(id) {
			valid[id] = true
		}
	}
	for _, ws := range workspacesOf(data) {
		gid, _ := ws.Get("groupId")
		if jsvalue.Truthy(gid) && (!comparable(gid) || !valid[gid]) {
			ws.Set("groupId", nil)
		}
	}
	return true
}

func comparable(v any) bool {
	switch v.(type) {
	case []any, *jsvalue.Object:
		return false
	}
	return true
}

// visualOrder stores the workspaces as the sidebar shows them: each group's in group order, then the ungrouped ones.
func visualOrder(data *jsvalue.Object) {
	if g, _ := data.Get("groups"); !jsvalue.Truthy(g) {
		data.Set("groups", []any{})
	}
	groups := groupsOf(data)
	valid := map[string]bool{}
	for _, g := range groups {
		valid[g.String("id")] = true
	}
	byGroup := map[string][]*jsvalue.Object{}
	var ungrouped []*jsvalue.Object
	for _, ws := range workspacesOf(data) {
		gid := ws.String("groupId")
		if gid != "" && valid[gid] {
			byGroup[gid] = append(byGroup[gid], ws)
		} else {
			ungrouped = append(ungrouped, ws)
		}
	}
	var ordered []*jsvalue.Object
	for _, g := range groups {
		ordered = append(ordered, byGroup[g.String("id")]...)
	}
	setObjects(data, "workspaces", append(ordered, ungrouped...))
}

// readWorkspaces is the normalised workspace list, nil when there is none; one that is not a list is copied to `.bak`.
func (s *Store) readWorkspaces() *jsvalue.Object {
	file := s.workspacesFile()
	v, ok := readJSON(file)
	if !ok {
		return nil
	}
	data, ok := v.(*jsvalue.Object)
	if !ok || !normalizeWorkspaces(data) {
		backup(file)
		return nil
	}
	return data
}

func (s *Store) emptyWorkspaces() *jsvalue.Object {
	return jsvalue.NewObject("workspaces", []any{}, "groups", []any{}, "sidebarCollapsed", false, "sidebarWidth", 240, "updatedAt", s.now())
}

func workspacesKey(data *jsvalue.Object) string {
	key := jsvalue.NewObject()
	if v, ok := data.Get("workspaces"); ok {
		key.Set("workspaces", v)
	}
	if v, ok := data.Get("groups"); ok && v != nil {
		key.Set("groups", v)
	} else {
		key.Set("groups", []any{})
	}
	for _, k := range []string{"activeWorkspaceId", "sidebarCollapsed", "sidebarWidth"} {
		if v, ok := data.Get(k); ok {
			key.Set(k, v)
		}
	}
	return string(jsvalue.Stringify(key, ""))
}

// writeWorkspaces writes a changed workspace list in visual order; an unchanged one is not written, committed or
// announced.
func (s *Store) writeWorkspaces(data *jsvalue.Object) error {
	visualOrder(data)
	key := workspacesKey(data)
	s.cacheMu.Lock()
	same := s.workspacesKey != nil && *s.workspacesKey == key
	s.cacheMu.Unlock()
	if same {
		return nil
	}
	data.Set("updatedAt", s.now())
	if s.owned() {
		if content, ok := s.commit(workspacesName, base(data), data); ok {
			data.Replace(content)
		} else {
			data.Set("stateDirty", true)
		}
	}
	if err := writeAtomic(s.workspacesFile(), data); err != nil {
		return err
	}
	key = workspacesKey(data)
	s.cacheMu.Lock()
	s.workspacesKey = &key
	s.cacheMu.Unlock()
	s.broadcastWorkspaces()
	return nil
}

// withWorkspaces runs fn on the workspace list under its lock; fn sees nil when there is none.
func (s *Store) withWorkspaces(fn func(data *jsvalue.Object) error) error {
	s.wsLock.Lock()
	defer s.wsLock.Unlock()
	return fn(s.readWorkspaces())
}

func findWorkspace(data *jsvalue.Object, id string) (*jsvalue.Object, int) {
	for i, ws := range workspacesOf(data) {
		if ws.String("id") == id {
			return ws, i
		}
	}
	return nil, -1
}

// Workspaces is GET /api/workspace: the list, groups, active workspace and sidebar.
func (s *Store) Workspaces() *jsvalue.Object {
	data := s.readWorkspaces()
	if data == nil {
		return jsvalue.NewObject("workspaces", []any{}, "groups", []any{}, "sidebarCollapsed", false, "sidebarWidth", 240)
	}
	data = jsvalue.Clone(data).(*jsvalue.Object)
	view := jsvalue.NewObject("workspaces", data.Array("workspaces"))
	if g, ok := data.Get("groups"); ok && g != nil {
		view.Set("groups", g)
	} else {
		view.Set("groups", []any{})
	}
	for _, k := range []string{"activeWorkspaceId", "sidebarCollapsed", "sidebarWidth"} {
		if v, ok := data.Get(k); ok {
			view.Set(k, v)
		}
	}
	return view
}

// ActiveWorkspaceID is the active workspace, or the first one when the active one is gone; "" when there is none.
func (s *Store) ActiveWorkspaceID() string {
	data := s.readWorkspaces()
	if active := data.String("activeWorkspaceId"); active != "" {
		if ws, _ := findWorkspace(data, active); ws != nil {
			return active
		}
	}
	if list := workspacesOf(data); len(list) > 0 {
		return list[0].String("id")
	}
	return ""
}

// Workspace is one workspace, nil when there is no such one.
func (s *Store) Workspace(id string) *jsvalue.Object {
	ws, _ := findWorkspace(s.readWorkspaces(), id)
	return ws
}

func nextWorkspaceName(list []*jsvalue.Object) string {
	max := float64(0)
	for _, ws := range list {
		if name := ws.String("name"); strings.HasPrefix(name, workspaceNamePrefix) {
			if n := jscompat.ParseInt(name[len(workspaceNamePrefix):], 10); n > max {
				max = n
			}
		}
	}
	return workspaceNamePrefix + jscompat.Number(max+1)
}

// CreateWorkspace adds a workspace for a folder with a default layout (its first tab of panelType, if given, and that
// tab's session).
func (s *Store) CreateWorkspace(directory, name, panelType string) (*jsvalue.Object, error) {
	st, err := os.Stat(directory)
	if err != nil {
		return nil, badRequest("Directory does not exist")
	}
	if !st.IsDir() {
		return nil, badRequest("Please enter a directory path, not a file")
	}
	wsID := "ws-" + s.cfg.NewID()
	layout, err := s.defaultLayout(wsID, directory, panelType)
	if err != nil {
		return nil, err
	}
	var workspace *jsvalue.Object
	err = s.withWorkspaces(func(data *jsvalue.Object) error {
		if data == nil {
			data = s.emptyWorkspaces()
		}
		wsName := jsvalue.TrimJS(name)
		if wsName == "" {
			wsName = nextWorkspaceName(workspacesOf(data))
		}
		m := s.layoutLock(wsID)
		m.Lock()
		err := s.writeLayout(wsID, layout)
		m.Unlock()
		if err != nil {
			return err
		}
		workspace = jsvalue.NewObject("id", wsID, "name", wsName, "directories", []any{directory})
		data.Set("workspaces", append(data.Array("workspaces"), workspace))
		return s.writeWorkspaces(data)
	})
	if err != nil {
		return nil, err
	}
	s.writePrompts(workspace)
	return workspace, nil
}

// UpdateActive stores the active workspace and the sidebar's state from the body of PATCH /api/workspace/active, each
// field present as given.
func (s *Store) UpdateActive(body *jsvalue.Object) error {
	return s.withWorkspaces(func(data *jsvalue.Object) error {
		if data == nil {
			data = s.emptyWorkspaces()
		}
		for _, k := range []string{"activeWorkspaceId", "sidebarCollapsed", "sidebarWidth"} {
			if v, ok := body.Get(k); ok {
				data.Set(k, v)
			}
		}
		return s.writeWorkspaces(data)
	})
}

// UpdateWorkspaceDirectories replaces a workspace's folders when they changed.
func (s *Store) UpdateWorkspaceDirectories(id string, directories []string) error {
	var changed *jsvalue.Object
	err := s.withWorkspaces(func(data *jsvalue.Object) error {
		ws, _ := findWorkspace(data, id)
		if ws == nil {
			return nil
		}
		cur, _ := ws.Get("directories")
		next := jsvalue.StringArray(directories)
		if _, has := ws.Get("directories"); has && jsvalue.Equal(cur, next) {
			return nil
		}
		ws.Set("directories", next)
		changed = ws
		return s.writeWorkspaces(data)
	})
	if err == nil && changed != nil {
		s.writePrompts(changed)
	}
	return err
}

// WorkspaceTab is a tab with the workspace it belongs to.
type WorkspaceTab struct {
	Workspace *jsvalue.Object
	Tab       *jsvalue.Object
}

// WorkspaceTabs is every tab of every workspace, in list and tree order (read without locks, as a lookup).
func (s *Store) WorkspaceTabs() []WorkspaceTab {
	var out []WorkspaceTab
	for _, ws := range workspacesOf(s.readWorkspaces()) {
		id := ws.String("id")
		if !ValidWorkspaceID(id) {
			continue
		}
		l := s.readLayout(id)
		for _, t := range allTabs(root(l)) {
			out = append(out, WorkspaceTab{Workspace: ws, Tab: t})
		}
	}
	return out
}

// Panes are the panes of a layout in tree order.
func Panes(layout *jsvalue.Object) []*jsvalue.Object { return panes(root(layout)) }

// Tabs are a pane's tabs.
func Tabs(pane *jsvalue.Object) []*jsvalue.Object { return tabsOf(pane) }
