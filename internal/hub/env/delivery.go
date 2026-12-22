package env

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// Delivery is how far the screen's environment got: Machines are the working machines of the screen's tenants (and
// team), Reported those that said what they hold, Current those that hold the list the hub has for them now. LastAt is
// the latest report.
type Delivery struct {
	Machines int     `json:"machines"`
	Reported int     `json:"reported"`
	Current  int     `json:"current"`
	LastAt   *string `json:"lastAt"`
	// Rows are the machines one by one, for the admin's table on «Применение».
	Rows []MachineDelivery `json:"rows"`
}

// MachineDelivery is one machine on «Применение»: whether it holds the current list (State "current"), holds an older
// one ("stale") or never said what it holds ("silent"); OK and Total count the items of its last report that went in;
// At is that report; Online is whether the machine was seen in the last few minutes.
type MachineDelivery struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	State  string  `json:"state"`
	OK     int     `json:"ok"`
	Total  int     `json:"total"`
	At     *string `json:"at"`
	Online bool    `json:"online"`
}

// onlineWithin is how recently a machine must have been seen to count as on line in the table.
const onlineWithin = 5 * time.Minute

// ItemDelivery is what the machines said about one item: how many put it in, how many keep it without being able to
// load it yet, how many failed it, and the first reason one of them gave.
type ItemDelivery struct {
	OK      int     `json:"ok"`
	Pending int     `json:"pending"`
	Error   int     `json:"error"`
	Message *string `json:"message"`
}

// maxDeliveryMachines: past this many working machines the screen's delivery is not computed (null): it is read from every
// machine's state, and the screen shows no per-machine statuses anyway.
var maxDeliveryMachines = 200

// delivery reads what the machines of the screen hold. Only the reports of machines whose list is the current one are
// counted per item: an older list says nothing about the items the screen shows now. Nil when the screen reaches more
// than maxDeliveryMachines machines.
func (q *req) delivery(tenants []store.Space, team string) (*Delivery, map[string]*ItemDelivery, error) {
	total := 0
	for _, sp := range tenants {
		n, err := q.st.CountWorkingMachines(q.ctx, sp.ID)
		if err != nil {
			return nil, nil, err
		}
		total += n
	}
	if total > maxDeliveryMachines {
		return nil, nil, nil
	}
	d := &Delivery{Rows: []MachineDelivery{}}
	now := q.s.now()
	items := map[string]*ItemDelivery{}
	var last int64
	for _, sp := range tenants {
		ms, err := q.st.MachinesBySpace(q.ctx, sp.ID)
		if err != nil {
			return nil, nil, err
		}
		states, err := q.st.EnvStatesBySpace(q.ctx, sp.ID) // one query for the tenant, not one per machine
		if err != nil {
			return nil, nil, err
		}
		memo := map[string]wantList{}
		for _, m := range ms {
			if m.RevokedAt != nil || m.DisabledAt != nil || (team != "" && m.TeamID != team) {
				continue
			}
			d.Machines++
			want := q.s.machineListMemo(q.w, sp.ID, m, memo)
			name := m.Name
			if name == "" {
				name = m.Hostname
			}
			row := MachineDelivery{ID: m.ID, Name: name, State: "silent",
				Online: m.LastSeenAt != nil && now.Sub(*m.LastSeenAt) < onlineWithin}
			st, found := states[m.ID]
			if !found || st.At.IsZero() {
				// The hub sends no first empty list, so a machine that should hold nothing and never got anything holds
				// what it should.
				if want.empty() {
					d.Current++
					row.State = "current"
				}
				d.Rows = append(d.Rows, row)
				continue
			}
			d.Reported++
			row.State, row.At = "stale", msStr(st.At.UnixMilli())
			if ms := st.At.UnixMilli(); ms > last {
				last = ms
			}
			var applied []hubproto.EnvApplied
			_ = json.Unmarshal([]byte(st.Applied), &applied)
			row.Total = len(applied)
			for _, a := range applied {
				if a.Status == hubproto.EnvOK {
					row.OK++
				}
			}
			if !want.holds(st.Hash) {
				d.Rows = append(d.Rows, row)
				continue
			}
			d.Current++
			row.State = "current"
			d.Rows = append(d.Rows, row)
			for _, a := range applied {
				it := items[a.ItemID]
				if it == nil {
					it = &ItemDelivery{}
					items[a.ItemID] = it
				}
				switch a.Status {
				case hubproto.EnvOK:
					it.OK++
				case hubproto.EnvPending:
					it.Pending++
				default:
					it.Error++
				}
				if a.Status != hubproto.EnvOK && a.Message != "" && it.Message == nil {
					it.Message = strp(a.Message)
				}
			}
		}
	}
	d.LastAt = msStr(last)
	return d, items, nil
}

// wantList is the list the hub computes for a machine. A machine that has not said hello to this hub process yet has
// not told whether it has the feature environment.setup, so both lists (with and without the setup kinds) count as its
// own: what it reported last is one of them.
type wantList struct {
	items  []hubproto.EnvItem
	hashes []string
	// installation: the installation's settings come with the list, so it is sent even without items.
	installation bool
}

func (w wantList) empty() bool { return len(w.items) == 0 && !w.installation }

// holds says whether a reported hash is the machine's current list.
func (w wantList) holds(hash string) bool { return slices.Contains(w.hashes, hash) }

// machineList is the list a machine of a tenant is to hold now.
func (s *Service) machineList(w *world, spaceID string, m store.Machine) wantList {
	return s.machineListMemo(w, spaceID, m, nil)
}

// machineListMemo is machineList that computes the list once per (team, features) in memo: the machines of a team hold
// the same list.
func (s *Service) machineListMemo(w *world, spaceID string, m store.Machine, memo map[string]wantList) wantList {
	setup, known, ex := false, true, Extra{}
	if s.push != nil {
		setup, known = s.push.SetupOf(m.ID)
		ex = s.push.ExtraOf(m.ID)
	}
	ex.OS = cmp.Or(ex.OS, m.OS)
	owner := ""
	if len(w.groups) > 0 || len(w.providers) > 0 {
		owner = s.db.S().AsPerson(context.Background(), m).CreatedBy // with these the list depends on the owner's choices
	}
	block := func(ex Extra) *hubproto.InstallationBlock {
		b, err := s.inst.blockFor(context.Background(), w.org.ID, ex)
		if err != nil {
			s.log.Warn("installation settings not read", "org", w.org.ID, "error", err)
		}
		return b
	}
	inst := block(ex)
	key := fmt.Sprintf("%s/%s/%s/%t/%t/%t/%t/%t/%t/%t/%t/%t/%t/%t/%t/%s/%s", spaceID, m.TeamID, owner, setup, known, ex.Claude, ex.Apps, ex.Packs, ex.AppsConsent, ex.Providers, ex.ProvidersV2, ex.InstallationPresets, ex.InstallationChecks, ex.Links, ex.Mark, ex.OS,
		hubproto.EnvSetHashWith("", "", nil, inst))
	if v, ok := memo[key]; ok {
		return v
	}
	items := MachineItems(w, spaceID, m.TeamID, owner, setup, ex)
	inst = blockOf(inst, w, owner, items, ex)
	out := wantList{items: items, installation: inst != nil,
		hashes: []string{hubproto.EnvSetHashWith(hubproto.EnvHash(items), AppsConsentFor(w.org, ex), LinksFor(w.org, ex), inst)}}
	if !known {
		// As the newest agent holds it, with the setup and without, and as the agents of the versions before do.
		for i, ex := range append([]Extra{noSetup, All}, All.earlier()...) {
			ex.OS = m.OS
			full := MachineItems(w, spaceID, m.TeamID, owner, i > 0, ex)
			inst := blockOf(block(ex), w, owner, full, ex)
			out.hashes = append(out.hashes, hubproto.EnvSetHashWith(hubproto.EnvHash(full), AppsConsentFor(w.org, ex), LinksFor(w.org, ex), inst))
			if len(out.items) == 0 {
				out.items = full
			}
		}
	}
	if memo != nil {
		memo[key] = out
	}
	return out
}
