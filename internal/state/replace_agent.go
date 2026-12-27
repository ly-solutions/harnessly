package state

import (
	"errors"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
)

// ReplaceAgent changes the panel kind, launch identity and native binding in
// one layout write. Reject a tab that changed while the candidate booted.
func (s *Store) ReplaceAgent(session, oldPanel, oldProfile, panel string, launch *jsvalue.Object, fresh bool) error {
	changed := false
	err := s.mutateTab(session, func(tab *jsvalue.Object) bool {
		prior := tab.Object(s.cfg.MetaKey).Object("launch")
		if tab.String("panelType") != oldPanel || prior.String("profile") != oldProfile {
			return false
		}
		for _, k := range []string{"readOnly", "subscriptionOnly", "light"} {
			if flag, _ := prior.Get(k); flag == true {
				return false
			}
		}
		meta, _ := MergeMeta(tab.Object(s.cfg.MetaKey), jsvalue.NewObject("launch", launch))
		tab.Set(s.cfg.MetaKey, meta)
		tab.Set("panelType", panel)
		if fresh {
			tab.Delete("agentState")
			for _, key := range legacyKey {
				tab.Delete(key)
			}
			ProviderOfPanel(panel).ensureState(tab)
		}
		changed = true
		return true
	})
	if err == nil && !changed {
		return errors.New("agent launch changed during replacement")
	}
	return err
}
