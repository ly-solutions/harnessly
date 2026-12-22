package hlcli

import "time"

// cliSync is how one of the person's lists follows them to their machines (cmd/runtime/person_sync.go): the accounts,
// the connections, the memory. A runtime of before says none.
type cliSync struct {
	On      bool          `json:"on"`
	State   string        `json:"state"`
	Message string        `json:"message"`
	At      int64         `json:"at"`
	Here    []cliSyncLeft `json:"here"`
	Waiting []cliSyncLeft `json:"waiting"`
}

type cliSyncLeft struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// explains says whether the sync is why something is not here.
func (s *cliSync) explains() bool {
	return s != nil && (len(s.Waiting) > 0 || s.State != "ok" && s.State != "off")
}

// printSync says what is true of the sync, and a line for each thing that did not travel with what would let it.
func (c *cli) printSync(what string, s *cliSync) {
	if s == nil {
		return
	}
	at := ""
	if s.At != 0 {
		at = " (last sync " + time.UnixMilli(s.At).Local().Format("2006-01-02 15:04:05") + ")"
	}
	c.out("%s on your machines: %s%s\n", what, s.Message, at)
	for _, l := range s.Here {
		c.out("  ! stays here: %s (%s). %s\n", l.Name, l.Reason, l.Message)
	}
	for _, l := range s.Waiting {
		c.out("  ! waits: %s (%s). %s\n", l.Name, l.Reason, l.Message)
	}
}
