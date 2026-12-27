package state

import (
	"path"
	"regexp"
	"strings"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// The tab fields the status keeper writes, found by the tab's session name. When the cluster owns the state such a
// change goes to it as the fields it set and removed, so it never overwrites what the cluster changed meanwhile; the
// disk gets it at once, marked dirty when the cluster could not take it.

func (s *Store) mutateTab(sessionName string, fn func(tab *jsvalue.Object) bool) error {
	wsID, _, _, ok := s.cfg.Tmux.ParseSessionName(sessionName)
	if !ok || !ValidWorkspaceID(wsID) {
		return nil
	}
	m := s.layoutLock(wsID)
	m.Lock()
	defer m.Unlock()
	layout := s.readLayout(wsID)
	tab := tabBySession(layout, sessionName)
	if layout == nil || tab == nil {
		return nil
	}
	before := jsvalue.Clone(tab).(*jsvalue.Object)
	if !fn(tab) {
		return nil
	}
	layout.Set("updatedAt", s.now())
	return s.writeTabChange(wsID, layout, sessionName, before, tab)
}

func (s *Store) writeTabChange(wsID string, layout *jsvalue.Object, sessionName string, before, after *jsvalue.Object) error {
	if !s.owned() {
		return s.writeLayout(wsID, layout)
	}
	if set, unset := tabStateDiff(before, after); set != nil && !s.patch(layoutName(wsID), sessionName, set, unset) {
		layout.Set("stateDirty", true)
	}
	return s.writeLayoutLocal(wsID, layout)
}

// Provider names the agent CLI whose conversation a tab holds.
type Provider string

const (
	Claude      Provider = "claude"
	Codex       Provider = "codex"
	Antigravity Provider = "antigravity"
)

// The conversation fields: Claude's are also kept under the older top-level keys.
var legacyKey = map[string]string{"sessionId": "claudeSessionId", "jsonlPath": "claudeJsonlPath", "summary": "claudeSummary"}

func nullable(v any) any {
	if s, ok := v.(string); ok {
		return s
	}
	return nil
}

func (p Provider) state(tab *jsvalue.Object) *jsvalue.Object {
	st := tab.Object("agentState")
	if st != nil {
		if id, _ := st.Get("providerId"); id == string(p) {
			return st
		}
	}
	return nil
}

func (p Provider) ensureState(tab *jsvalue.Object) *jsvalue.Object {
	if st := p.state(tab); st != nil {
		return st
	}
	seeded := jsvalue.NewObject("providerId", string(p), "sessionId", nil, "jsonlPath", nil, "summary", nil)
	if p == Claude {
		for _, f := range []string{"sessionId", "jsonlPath", "summary"} {
			v, _ := tab.Get(legacyKey[f])
			seeded.Set(f, nullable(v))
		}
	}
	tab.Set("agentState", seeded)
	return seeded
}

// read is the stored value of a conversation field; defined is false for a Claude field its agentState lacks, which
// differs from every value, null included.
func (p Provider) read(tab *jsvalue.Object, field string) (v any, defined bool) {
	st := p.state(tab)
	if p != Claude {
		if st == nil {
			return nil, true
		}
		v, _ = st.Get(field)
		return v, true
	}
	if st != nil {
		v, has := st.Get(field)
		if !has {
			return nil, false
		}
		if v != nil {
			return v, true
		}
	}
	v, _ = tab.Get(legacyKey[field])
	return v, true
}

func (p Provider) write(tab *jsvalue.Object, field string, value any) {
	p.ensureState(tab).Set(field, value)
	if p == Claude {
		tab.Set(legacyKey[field], value)
	}
}

var uuidRe = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// readField reads a field; a Claude tab that lost its id but kept its transcript path still knows its session, the
// transcript's file name.
func (p Provider) readField(tab *jsvalue.Object, field string) (any, bool) {
	v, defined := p.read(tab, field)
	if field != "sessionId" || p != Claude || v != nil {
		return v, defined
	}
	jsonl, _ := p.read(tab, "jsonlPath")
	if s, _ := jsonl.(string); s != "" {
		if id := strings.TrimSuffix(path.Base(s), ".jsonl"); uuidRe.MatchString(id) {
			return id, true
		}
	}
	return nil, true
}

// AgentState is a conversation update; a nil field is left alone, a pointer to nil stores null.
type AgentState struct {
	SessionID, JsonlPath, Summary, LastUserMessage *any
}

// Value is a field of AgentState: a string, or nil for null.
func Value(v any) *any { return &v }

// UpdateTabAgentState stores what changed of a tab's conversation and its last prompt.
func (s *Store) UpdateTabAgentState(sessionName string, p Provider, st AgentState) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		return applyTabAgentState(tab, p, st)
	})
}

func applyTabAgentState(tab *jsvalue.Object, p Provider, st AgentState) bool {
	changed := false
	for _, f := range []struct {
		field string
		v     *any
	}{{"sessionId", st.SessionID}, {"jsonlPath", st.JsonlPath}, {"summary", st.Summary}} {
		if f.v == nil {
			continue
		}
		if cur, defined := p.readField(tab, f.field); !defined || !jsvalue.SameValue(cur, *f.v) {
			p.write(tab, f.field, *f.v)
			changed = true
		}
	}
	if st.LastUserMessage != nil {
		cur, has := tab.Get("lastUserMessage")
		if !has || !jsvalue.SameValue(cur, *st.LastUserMessage) {
			tab.Set("lastUserMessage", *st.LastUserMessage)
			changed = true
		}
	}
	return changed
}

// UpdateTabAgentSessionID stores a tab's conversation id (nil clears it).
func (s *Store) UpdateTabAgentSessionID(sessionName string, p Provider, sessionID any) error {
	return s.UpdateTabAgentState(sessionName, p, AgentState{SessionID: &sessionID})
}

// UpdateTabAgentSummary stores a tab's conversation summary.
func (s *Store) UpdateTabAgentSummary(sessionName string, p Provider, summary any) error {
	return s.UpdateTabAgentState(sessionName, p, AgentState{Summary: &summary})
}

// StoreRecoveredAgentSession stores a session found on disk. The stored id itself is compared: a Claude tab reads its
// id back from the transcript path, so a tab whose id is null would look up to date.
func (s *Store) StoreRecoveredAgentSession(sessionName string, p Provider, sessionID, jsonlPath string) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		return applyRecoveredSession(tab, p, sessionID, jsonlPath)
	})
}

func applyRecoveredSession(tab *jsvalue.Object, p Provider, sessionID, jsonlPath string) bool {
	var stored any
	if st := tab.Object("agentState"); st != nil {
		stored, _ = st.Get("sessionId")
	}
	if stored == nil {
		stored, _ = tab.Get("claudeSessionId")
	}
	cur, _ := p.read(tab, "jsonlPath")
	if stored == sessionID && cur == jsonlPath {
		return false
	}
	p.write(tab, "sessionId", sessionID)
	p.write(tab, "jsonlPath", jsonlPath)
	return true
}

// TabRecovery repairs a Claude id only if the tab still has the binding
// read by the scan. Matched is meaningful after a successful batch.
type TabRecovery struct {
	TabID, PreviousPath  string
	PreviousID           *string
	SessionID, JSONLPath string
	Matched              bool
}

func (r *TabRecovery) apply(tab *jsvalue.Object) bool {
	if r == nil || r.TabID == "" || tab.String("id") != r.TabID || ProviderOfPanel(tab.String("panelType")) != Claude ||
		r.SessionID == "" || r.JSONLPath == "" {
		return false
	}
	st := tab.Object("agentState")
	if st != nil && st.String("providerId") != string(Claude) {
		return false
	}
	// A live id may have appeared since the scan, including in an old
	// layout's top-level field. Do not compare the id derived from the path.
	stored, _ := st.Get("sessionId")
	if stored == nil {
		stored, _ = tab.Get("claudeSessionId")
	}
	path, _ := st.Get("jsonlPath")
	if path == nil {
		path, _ = tab.Get("claudeJsonlPath")
	}
	if stored == r.SessionID && path == r.JSONLPath {
		r.Matched = true // another lookup has already made this repair
		return false
	}
	if (r.PreviousID == nil && stored != nil) || (r.PreviousID != nil && stored != *r.PreviousID) {
		return false
	}
	if path != r.PreviousPath && !(path == nil && r.PreviousPath == "") {
		return false
	}
	r.Matched = true
	return applyRecoveredSession(tab, Claude, r.SessionID, r.JSONLPath)
}

// AdoptAgentSession gives a tab that keeps no session of its agent the one its chat's record holds. A resume reads the
// tab, and a tab whose agent was cut before a turn of it ended has neither a transcript path nor a history entry to
// recover the id from. Repair a conflicting Codex id only when both records point
// to the same rollout and its filename independently confirms the chat id.
func (s *Store) AdoptAgentSession(sessionName string, p Provider, sessionID, jsonlPath string) (adopted bool, err error) {
	if sessionID == "" {
		return false, nil
	}
	err = s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		if v, _ := p.readField(tab, "sessionId"); v != nil && v != "" {
			stored, _ := p.readField(tab, "jsonlPath")
			if p != Codex || v == sessionID || stored != jsonlPath || !uuidRe.MatchString(sessionID) ||
				!strings.HasSuffix(jsonlPath, "-"+sessionID+".jsonl") {
				return false
			}
		}
		p.write(tab, "sessionId", sessionID)
		if jsonlPath != "" {
			p.write(tab, "jsonlPath", jsonlPath)
		}
		adopted = true
		return true
	})
	return adopted, err
}

// UpdateTabLastUserMessage stores the tab's last prompt (nil stores null).
func (s *Store) UpdateTabLastUserMessage(sessionName string, message any) error {
	return s.UpdateTabAgentState(sessionName, "", AgentState{LastUserMessage: &message})
}

// UpdateTabCliStatus persists the tab's agent state, when it was dismissed (nil: absent) and its last hook event
// (stored as null when absent).
func (s *Store) UpdateTabCliStatus(sessionName string, cliState string, dismissedAt *any, lastEventName any) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		return applyTabCliStatus(tab, cliState, dismissedAt, lastEventName)
	})
}

func applyTabCliStatus(tab *jsvalue.Object, cliState string, dismissedAt *any, lastEventName any) bool {
	curState, _ := tab.Get("cliState")
	curDismissed, hasDismissed := tab.Get("dismissedAt")
	curEvent, _ := tab.Get("lastEventName")
	sameDismissed := (dismissedAt == nil && !hasDismissed) || (dismissedAt != nil && hasDismissed && jsvalue.SameValue(curDismissed, *dismissedAt))
	if curState == cliState && sameDismissed && jsvalue.SameValue(curEvent, lastEventName) {
		return false
	}
	tab.Set("cliState", cliState)
	if dismissedAt == nil {
		tab.Delete("dismissedAt")
	} else {
		tab.Set("dismissedAt", *dismissedAt)
	}
	tab.Set("lastEventName", lastEventName)
	return true
}

// TabBatchKind distinguishes the tab update kinds executed together by ApplyTabBatch.
type TabBatchKind uint8

const (
	TabBatchCliStatus TabBatchKind = iota + 1
	TabBatchAgentState
	TabBatchRecoverSession
)

// TabBatchOp is one tab status or agent-state update to apply as part of a workspace batch.
type TabBatchOp struct {
	SessionName   string
	Kind          TabBatchKind
	CliState      string
	DismissedAt   *any
	LastEventName any
	Provider      Provider
	AgentState    AgentState
	Recovery      *TabRecovery
}

// ApplyTabBatch applies a batch of status/agent updates with one layout.json read and at most one write per workspace,
// avoiding O(N * layoutSize) re-parsing and serialization during startup scans and status bursts.
func (s *Store) ApplyTabBatch(ops []TabBatchOp) error {
	if len(ops) == 0 {
		return nil
	}
	byWS := map[string][]TabBatchOp{}
	var wsOrder []string
	for _, op := range ops {
		if op.Recovery != nil {
			op.Recovery.Matched = false
		}
		wsID, _, _, ok := s.cfg.Tmux.ParseSessionName(op.SessionName)
		if !ok || !ValidWorkspaceID(wsID) {
			continue
		}
		if _, seen := byWS[wsID]; !seen {
			wsOrder = append(wsOrder, wsID)
		}
		byWS[wsID] = append(byWS[wsID], op)
	}
	var firstErr error
	for _, wsID := range wsOrder {
		if err := s.applyWorkspaceTabBatch(wsID, byWS[wsID]); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Store) applyWorkspaceTabBatch(wsID string, ops []TabBatchOp) error {
	m := s.layoutLock(wsID)
	m.Lock()
	defer m.Unlock()
	entry := s.readBatchLayout(wsID)
	if entry == nil {
		return nil
	}
	layout, bySession := entry.layout, entry.bySession
	beforeBySession := make(map[string]*jsvalue.Object)
	var changedOrder []string
	for _, op := range ops {
		tab := bySession[op.SessionName]
		if tab == nil {
			continue
		}
		var snap *jsvalue.Object
		if _, recorded := beforeBySession[op.SessionName]; !recorded {
			snap = jsvalue.Clone(tab).(*jsvalue.Object)
		}
		var changed bool
		switch op.Kind {
		case TabBatchCliStatus:
			changed = applyTabCliStatus(tab, op.CliState, op.DismissedAt, op.LastEventName)
		case TabBatchAgentState:
			changed = applyTabAgentState(tab, op.Provider, op.AgentState)
		case TabBatchRecoverSession:
			changed = op.Recovery.apply(tab)
		}
		if !changed {
			continue
		}
		if snap != nil {
			beforeBySession[op.SessionName] = snap
			changedOrder = append(changedOrder, op.SessionName)
		}
	}
	if len(changedOrder) == 0 {
		s.keepBatchLayout(entry)
		return nil
	}
	layout.Set("updatedAt", s.now())
	owned := s.owned()
	changed := false
	for _, sn := range changedOrder {
		set, unset := tabStateDiff(beforeBySession[sn], bySession[sn])
		if set == nil {
			continue
		}
		changed = true
		if owned && !s.patch(layoutName(wsID), sn, set, unset) {
			layout.Set("stateDirty", true)
		}
	}
	if !changed {
		return nil
	}
	return s.writeBatchLayout(entry)
}

// The metadata keys a merge may set.
var metaKeys = []string{"launch", "mode", "from"}

// MergeMeta merges a patch into a tab's metadata: each patch key with a value replaces the stored one, keys outside the
// known ones are ignored and stored keys the patch does not name stay. changed is false when nothing differs.
func MergeMeta(current, patch *jsvalue.Object) (next *jsvalue.Object, changed bool) {
	next = jsvalue.NewObject()
	if current != nil {
		next.Assign(current)
	}
	for _, k := range metaKeys {
		v, ok := patch.Get(k)
		if !ok {
			continue
		}
		cur, has := next.Get(k)
		if has && metaSame(cur, v) {
			continue
		}
		next.Set(k, v)
		changed = true
	}
	return next, changed
}

// UpdateTabMeta merges a patch into the platform metadata of the tab running sessionName and answers the stored
// metadata; nil when that tab does not exist.
func (s *Store) UpdateTabMeta(sessionName string, patch *jsvalue.Object) (*jsvalue.Object, error) {
	var stored *jsvalue.Object
	err := s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		next, changed := MergeMeta(tab.Object(s.cfg.MetaKey), patch)
		stored = next
		if !changed {
			return false
		}
		tab.Set(s.cfg.MetaKey, next)
		return true
	})
	return stored, err
}

// metaSame is equality for metadata values: plain objects by their keys and values, anything else by identity.
func metaSame(a, b any) bool {
	x, ok1 := a.(*jsvalue.Object)
	y, ok2 := b.(*jsvalue.Object)
	if !ok1 || !ok2 {
		switch a.(type) {
		case []any, *jsvalue.Object:
			return false
		}
		return a == b
	}
	if x.Len() != y.Len() {
		return false
	}
	for _, k := range x.Keys() {
		xv, _ := x.Get(k)
		yv, has := y.Get(k)
		if !has || !metaSame(xv, yv) {
			return false
		}
	}
	return true
}

// SessionID is the conversation id a tab of this provider holds, nil when none.
func (p Provider) SessionID(tab *jsvalue.Object) any {
	v, _ := p.readField(tab, "sessionId")
	return v
}

// ProviderOfPanel is the provider of a tab's panel type, "" for a panel that runs no agent.
func ProviderOfPanel(panelType any) Provider {
	switch panelType {
	case "claude-code":
		return Claude
	case "codex-cli":
		return Codex
	case "antigravity-cli":
		return Antigravity
	}
	return ""
}

// MetaKey is the tab field holding the platform's metadata.
func (s *Store) MetaKey() string { return s.cfg.MetaKey }

// WriteSessionID stores a conversation id in a tab object the caller holds (not on disk).
func (p Provider) WriteSessionID(tab *jsvalue.Object, sessionID any) {
	p.write(tab, "sessionId", sessionID)
}

// SetTabLaunchApps writes the apps a tab's next launch turns on (launch.apps of its metadata), keeping the rest of the
// launch; an empty list removes them. A tab with no launch choice gets one of no model and no effort.
func (s *Store) SetTabLaunchApps(sessionName string, ids []string) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		meta := tab.Object(s.cfg.MetaKey)
		var launch *jsvalue.Object
		if meta != nil && meta.Object("launch") != nil {
			launch = jsvalue.Clone(meta.Object("launch")).(*jsvalue.Object)
		} else {
			launch = jsvalue.NewObject("model", nil, "effort", nil)
		}
		if len(ids) == 0 {
			if !launch.Has("apps") {
				return false
			}
			launch.Delete("apps")
		} else {
			list := make([]any, len(ids))
			for i, id := range ids {
				list[i] = id
			}
			launch.Set("apps", list)
		}
		next, changed := MergeMeta(meta, jsvalue.NewObject("launch", launch))
		if !changed {
			return false
		}
		tab.Set(s.cfg.MetaKey, next)
		return true
	})
}

// TabLaunch is the launch choice a tab's metadata remembers: an object of a nullable-string model and effort (and the
// backend profile's id, when the chat runs on one), nil for none (or a malformed one).
func (s *Store) TabLaunch(tab *jsvalue.Object) *jsvalue.Object {
	l := tab.Object(s.cfg.MetaKey).Object("launch")
	if l == nil {
		return nil
	}
	m, _ := l.Get("model")
	e, _ := l.Get("effort")
	_, ms := m.(string)
	_, es := e.(string)
	if !l.Has("model") || !l.Has("effort") || (m != nil && !ms) || (e != nil && !es) {
		return nil
	}
	out := jsvalue.NewObject("model", m, "effort", e)
	if p, ok := l.Get("profile"); ok {
		if name, isStr := p.(string); isStr && name != "" {
			out.Set("profile", name)
		}
	}
	if a, ok := l.Get("apps"); ok {
		if list, isList := a.([]any); isList && len(list) > 0 {
			out.Set("apps", list)
		}
	}
	if f, ok := l.Get("fast"); ok && f == true {
		out.Set("fast", true)
	}
	if p, ok := l.Get("permission"); ok {
		if mode, isStr := p.(string); isStr && mode != "" {
			out.Set("permission", mode)
		}
	}
	return out
}

// SetTabLaunchModes writes the fast and permission modes a tab's next launch starts in (launch.fast and
// launch.permission of its metadata), keeping the rest of the launch; off and "" remove them. A tab with no
// launch choice gets one of no model and no effort.
func (s *Store) SetTabLaunchModes(sessionName string, fast bool, permission string) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		meta := tab.Object(s.cfg.MetaKey)
		var launch *jsvalue.Object
		if meta != nil && meta.Object("launch") != nil {
			launch = jsvalue.Clone(meta.Object("launch")).(*jsvalue.Object)
		} else {
			launch = jsvalue.NewObject("model", nil, "effort", nil)
		}
		if fast {
			launch.Set("fast", true)
		} else {
			launch.Delete("fast")
		}
		if permission != "" {
			launch.Set("permission", permission)
		} else {
			launch.Delete("permission")
		}
		next, changed := MergeMeta(meta, jsvalue.NewObject("launch", launch))
		if !changed {
			return false
		}
		tab.Set(s.cfg.MetaKey, next)
		return true
	})
}

// SetTabLaunchModel writes the model and the effort a tab's next launch starts with (launch.model and launch.effort of
// its metadata), keeping the rest of the launch; "" leaves the CLI's own.
func (s *Store) SetTabLaunchModel(sessionName, model, effort string) error {
	return s.mutateTab(sessionName, func(tab *jsvalue.Object) bool {
		meta := tab.Object(s.cfg.MetaKey)
		var launch *jsvalue.Object
		if meta != nil && meta.Object("launch") != nil {
			launch = jsvalue.Clone(meta.Object("launch")).(*jsvalue.Object)
		} else {
			launch = jsvalue.NewObject("model", nil, "effort", nil)
		}
		for key, v := range map[string]string{"model": model, "effort": effort} {
			if v != "" {
				launch.Set(key, v)
			} else {
				launch.Set(key, nil)
			}
		}
		next, changed := MergeMeta(meta, jsvalue.NewObject("launch", launch))
		if !changed {
			return false
		}
		tab.Set(s.cfg.MetaKey, next)
		return true
	})
}

// TabLaunchFast says whether the tab of a session starts in fast mode (launch.fast of its metadata): what a
// GPT chat's relay reads on each request. ok is false when no tab has the session.
func (s *Store) TabLaunchFast(sessionName string) (fast, ok bool) {
	wsID, _, _, valid := s.cfg.Tmux.ParseSessionName(sessionName)
	if !valid || !ValidWorkspaceID(wsID) {
		return false, false
	}
	m := s.layoutLock(wsID)
	m.Lock()
	defer m.Unlock()
	tab := tabBySession(s.readLayout(wsID), sessionName)
	if tab == nil {
		return false, false
	}
	f, _ := tab.Object(s.cfg.MetaKey).Object("launch").Get("fast")
	return f == true, true
}
