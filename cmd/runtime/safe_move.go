package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// The person moves the safe of a machine from its own file to the hub's safe and back (docs/safe.md, «Moving a machine
// to the hub's safe»). A machine registered before the hub had defaults keeps its file until somebody says otherwise; this
// is where the person does, on Settings → Machines or by the setting safe.place, with no line in runtime.env and no restart.
//
//	GET  <platform>/safe-place                       {safe: safePlaceView}; {} on a machine this is nothing for
//	POST <platform>/safe-place {to: hub|local, anyway?}   the move or the way back -> {safe}
//	POST <platform>/safe-place {name, use: here|hub}      one name both places have with different values -> {safe}
//	                                                 the person's page: a page session, same origin
//
// The move copies: a secret of the file goes to the hub under its own name, with its limits in the same write. A name the
// hub has with another value (or other limits) is written over in neither place; this machine goes on using its own until
// the person chooses. What does not go: the sign-ins of connectors, those of a Claude subscription, everything that was
// here before the machine became this person's. The keys of the API accounts and the credentials of the connections and of
// the MCP services go with their own lists (extproviders.Shared, connections.Service, mcpconn.Service), which know which of
// them may. An MCP service with two values is one of the names that wait for the choice; its list holds it (mcpconn.Two).
//
// The order makes any step a safe one to stop at: the copies, the names that stay (hub-move.json), the person's choice,
// the switch. Until the switch the machine works from its file, and a second press finds the copies equal and goes on.

const (
	// safeMoveBudget bounds one press; what is copied by then stays, and the next press goes on.
	safeMoveBudget = 30 * time.Second
	// safeAskHub bounds the question whether the hub is there, while the page waits for it.
	safeAskHub = 4 * time.Second
)

// personSafe is where the person wants the safe of this machine; ok is false until they said.
func personSafe(dataDir string) (string, bool) {
	raw, err := os.ReadFile(personSafeFile(dataDir))
	if v := strings.TrimSpace(string(raw)); err == nil && (v == safeModeHub || v == safeModeLocal) {
		return v, true
	}
	return "", false
}

func personSafeFile(dataDir string) string { return filepath.Join(dataDir, "v2", "safe-place") }

// Why a secret did not go.
const (
	heldClash    = "clash"      // the hub has another value under the name
	heldLimits   = "limits"     // the same value for other projects or sites
	heldPrivate  = "private"    // here before the machine became this person's
	heldSignIn   = "sign-in"    // a sign-in of a Claude subscription
	heldMachine  = "machine"    // of a connector, or of an MCP service, whose own list says what goes and what stays
	heldInHub    = "in-hub"     // after the way back: a sign-in of an MCP service that goes on being used from the hub
	heldAccount  = "account"    // an API account's own key; the accounts' sync gives it a name of its own
	heldUnread   = "unreadable" // the file does not open it
	heldNoLimits = "no-limits"  // the hub would drop its limits
	heldTooLarge = "too-large"
	heldFailed   = "failed"
	heldDiffers  = "differs" // after the way back: the file's value is in use again, the hub has another
)

// The two sides of a choice.
const (
	useHere = "here"
	useHub  = "hub"
)

// heldSecret is one name that stays in this machine's file.
type heldSecret struct {
	Reason string `json:"reason"`
	// OnHub: the hub has the name too.
	OnHub bool `json:"onHub,omitempty"`
}

// choices are the sides the person may take for the name.
func (h heldSecret) choices() []string {
	switch {
	case !h.OnHub:
	case h.Reason == heldClash, h.Reason == heldLimits, h.Reason == heldDiffers:
		return []string{useHere, useHub}
	case h.Reason == heldPrivate, h.Reason == heldSignIn:
		return []string{useHub}
	}
	return []string{}
}

// differs: nobody chose between the two values.
func (h heldSecret) differs() bool { return h.Reason == heldClash || h.Reason == heldPrivate }

// The steps a move stands at.
const (
	stepMoving   = "moving"
	stepMoved    = "moved"
	stepReturned = "returned"
)

// safeMove is what is remembered of the move: names and times, never a value.
type safeMove struct {
	Version int `json:"version"`
	// Person is whose hub safe it was made into (secrets.Owner).
	Person string `json:"person,omitempty"`
	// Handed: the machine was somebody else's before that person's, whatever the hub remembers of it later.
	Handed bool                  `json:"handed,omitempty"`
	Step   string                `json:"step,omitempty"`
	Held   map[string]heldSecret `json:"held,omitempty"`
	// Same is when a name was seen to have one value in both places (ms), Taken when the person chose the hub's value for
	// a name and the file kept its own.
	Same  map[string]int64 `json:"same,omitempty"`
	Taken map[string]int64 `json:"taken,omitempty"`
	// Common, after the way back, are the names whose value in the file was the hub's, and when: every other name is a
	// secret of this machine alone, whatever the hub has under it.
	Common map[string]int64 `json:"common,omitempty"`
}

func safeMoveFile(dir string) string { return filepath.Join(dir, "hub-move.json") }

func loadSafeMove(dir string) *safeMove {
	m := &safeMove{}
	if raw, err := os.ReadFile(safeMoveFile(dir)); err == nil {
		_ = json.Unmarshal(raw, m)
	}
	m.Version = 1
	for _, p := range []*map[string]int64{&m.Same, &m.Taken} {
		if *p == nil {
			*p = map[string]int64{}
		}
	}
	if m.Held == nil {
		m.Held = map[string]heldSecret{}
	}
	return m
}

func (m *safeMove) save(dir string) error {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return appstore.WriteFileAtomic(safeMoveFile(dir), raw)
}

// places are the names used from the file whatever the hub has under them, and the ones the hub's is used of
// (secrets.Safe.SetPlaces). A value put into the file after the look at it is no copy of the hub's.
func (m *safeMove) places(local *secrets.Store) (mine, copies []string) {
	put := putTimes(local)
	for _, seen := range []map[string]int64{m.Same, m.Taken} {
		for name, at := range seen {
			if put[name] <= at {
				copies = append(copies, name)
			}
		}
	}
	return slices.Collect(maps.Keys(m.Held)), copies
}

// common says whether the file's value of a name is still the one the person's other machines had at the way back.
func (m *safeMove) common(local *secrets.Store, name string) bool {
	at, ok := m.Common[name]
	return ok && local.Has(name) && putTimes(local)[name] <= at
}

// apart are the names the hub had another value of when it was last seen, which the file's stands for again.
func (m *safeMove) apart(local *secrets.Store) []string {
	names := slices.Collect(maps.Keys(m.Taken))
	for name, h := range m.Held {
		if h.differs() && h.OnHub {
			names = append(names, name)
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return !local.Has(name) })
}

// putTimes is when each secret of the file got its value.
func putTimes(local *secrets.Store) map[string]int64 {
	entries, _ := local.Entries()
	out := make(map[string]int64, len(entries))
	for _, e := range entries {
		out[e.Name] = e.UpdatedAt
	}
	return out
}

// renewed holds the names that got a new value here after they were copied and before the hub's safe came into use: the
// hub has the older one.
func (m *safeMove) renewed(local *secrets.Store) {
	put := putTimes(local)
	for name, at := range maps.Clone(m.Same) {
		if put[name] <= at {
			continue
		}
		if _, service := secrets.MCPCredential(name); service {
			m.hold(name, heldMachine, true) // its list compares the two (mcpconn)
			continue
		}
		m.hold(name, heldClash, true)
	}
}

// placesFor are the places of a safe that is about to work in a mode. The hub's safe may come by another way than the end
// of a move that was cut short (the installation's word, a line of the machine): the move ends there then.
func placesFor(dir string, local *secrets.Store, mode string) (mine, copies []string) {
	j := loadSafeMove(dir)
	if j.Step == stepMoving && strings.EqualFold(strings.TrimSpace(mode), safeModeHub) {
		j.renewed(local)
		j.Step = stepMoved
		logUnsaved(j.save(dir))
	}
	return j.places(local)
}

func (m *safeMove) hold(name, reason string, onHub bool) {
	m.Held[name] = heldSecret{Reason: reason, OnHub: onHub}
	delete(m.Same, name)
}

// stays holds a name whose new value stayed in the file though the safe is the hub's: a sign-in of a Claude subscription,
// whatever the hub has under the name (onHub), and what is put in its place where the hub has another value, which is then
// one of two like any other. was says that a sign-in gave place to such a one.
func (m *safeMove) stays(local *secrets.Store, name string, onHub bool) (was, changed bool) {
	value, _, err := local.Peek(name)
	if err != nil {
		return false, false
	}
	h, held := m.Held[name]
	switch {
	case held && (h.Reason == heldMachine || h.Reason == heldAccount || h.Reason == heldPrivate && secrets.IsAppName(name)):
		return false, false // these stay with every new value already
	case refuseSignIn(value) != nil:
		if _, service := secrets.MCPCredential(name); service {
			m.hold(name, heldMachine, onHub) // the list of the services says why it stays
			return false, true
		}
		if held && h.Reason == heldSignIn && h.OnHub == onHub {
			return false, false
		}
		m.hold(name, heldSignIn, onHub)
		delete(m.Taken, name)
		return false, true
	case held && h.Reason == heldSignIn:
		m.hold(name, heldClash, true)
		return true, true
	}
	return false, false
}

// safeStop is a move that was refused or cut short: a code for the page and words for the person.
type safeStop struct {
	Code string
	said *settingsctl.Said
}

func (s *safeStop) Error() string { return s.said.Message }
func (s *safeStop) Unwrap() error { return s.said }

func stopMove(code, message string) error {
	return &safeStop{Code: code, said: &settingsctl.Said{Message: message}}
}

var errSafeBudget = errors.New("the move took too long for one press")

// safeMover is the move of a data folder's safe.
type safeMover struct {
	d deps
	// one is one move, way back or choice at a time.
	one sync.Mutex
	// late are the names that stayed (stayed) while one was held, with whether the hub has them.
	lateMu sync.Mutex
	late   map[string]bool
}

var (
	safeMoversMu sync.Mutex
	safeMovers   = map[string]*safeMover{}
)

func safeMoverFor(d deps) *safeMover {
	safeMoversMu.Lock()
	defer safeMoversMu.Unlock()
	if m := safeMovers[d.DataDir]; m != nil {
		return m
	}
	m := &safeMover{d: d}
	safeMovers[d.DataDir] = m
	return m
}

func (m *safeMover) begin() (func(), error) {
	// What the runtime does by itself is short: it is waited for, and a move is not.
	for left := 20; !m.one.TryLock(); left-- {
		if left > 0 {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		return nil, stopMove("busy", locale.Pick("The move is going on already. Wait for it to end.", "Перенос уже идёт. Дождитесь, пока он закончится."))
	}
	return m.one.Unlock, nil
}

// stayed hears of a value that was put and stayed here (secrets.Store.KeepHere).
func (m *safeMover) stayed(name string, onHub bool) bool {
	sf := safeFor(m.d)
	if sf.at().Mode != safeModeHub {
		return false
	}
	if !m.one.TryLock() {
		m.lateMu.Lock()
		if m.late == nil {
			m.late = map[string]bool{}
		}
		m.late[name] = onHub
		m.lateMu.Unlock()
		go func() {
			m.one.Lock()
			defer m.one.Unlock()
			if sf.at().Mode == safeModeHub {
				logUnsaved(m.settle(sf, loadSafeMove(sf.dir)))
			}
		}()
		was, _ := loadSafeMove(sf.dir).stays(sf.store.Local, name, onHub)
		return was
	}
	defer m.one.Unlock()
	j := loadSafeMove(sf.dir)
	was, changed := j.stays(sf.store.Local, name, onHub)
	if changed {
		logUnsaved(j.save(sf.dir))
	}
	return was
}

func logUnsaved(err error) {
	if err != nil {
		agent.Log("warn", "safe: the names that stay were not written down", agent.F{K: "error", V: err.Error()})
	}
}

// settle puts the names that stay in force and writes them down, those that came while the lock was held among them.
func (m *safeMover) settle(sf *safe, j *safeMove) error {
	m.lateMu.Lock()
	late := m.late
	m.late = nil
	m.lateMu.Unlock()
	for name, onHub := range late {
		j.stays(sf.store.Local, name, onHub)
	}
	sf.store.SetPlaces(j.places(sf.store.Local))
	return j.save(sf.dir)
}

// safeLeft is one name that stays on the machine, as the page and the CLI are told it.
type safeLeft struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Reason  string   `json:"reason"`
	Message string   `json:"message"`
	Choices []string `json:"choices"`
}

// Where the safe of the machine stands.
const (
	safeOffer      = "offer"      // the file, and the hub's safe can be chosen
	safeUnfinished = "unfinished" // the same, after a move that was cut short
	safeOnHub      = "hub"        // the hub's safe
	safeByLine     = "line"       // a line of the machine decides
	safeBlocked    = "blocked"    // something stands in the way, the message says what
	safeNone       = "none"       // the hub keeps no safe for this machine
)

// safePlaceView is the safe's place and what can be done about it.
type safePlaceView struct {
	Place   string `json:"place"`
	State   string `json:"state"`
	Message string `json:"message"`
	// Chosen: the person said so, and not the installation or nobody.
	Chosen    bool `json:"chosen"`
	CanMove   bool `json:"canMove"`
	CanReturn bool `json:"canReturn"`
	// Handed: the machine was somebody else's before.
	Handed bool       `json:"handed,omitempty"`
	Left   []safeLeft `json:"left"`
	// Stays is how many credentials stay on the machine by their kind: the sign-ins of connectors and the keys of the
	// servers in the agents' own settings. The MCP services say themselves which of them stay (mcpSyncView).
	Stays int `json:"stays,omitempty"`
}

func (v safePlaceView) lines() []string {
	out := []string{v.Message}
	if v.Stays > 0 {
		out = append(out, locale.Pick("Sign-ins of connectors and keys of the agents' own servers stay on this machine.", "Входы коннекторов и ключи серверов из настроек агентов остаются на этой машине."))
	}
	for _, l := range v.Left {
		line := locale.Pick("Stays here: ", "Остаётся здесь: ") + l.Name + ". " + l.Message
		if len(l.Choices) > 0 {
			how := make([]string, 0, len(l.Choices))
			for _, c := range l.Choices {
				how = append(how, c+":"+l.ID)
			}
			line += locale.Pick(" Choose with: ", " Выбрать: ") + strings.Join(how, locale.Pick(" or ", " или "))
		}
		out = append(out, line)
	}
	return out
}

// place is what stands in the way of a move without asking the hub. ok is false for a machine this is nothing for: in no
// hub, or with a safe on a server of its own.
func (m *safeMover) place() (v safePlaceView, ok bool) {
	st := defaultsNow(m.d.DataDir)
	s := st.of(hubproto.DefaultSafe)
	mode := safeFor(m.d).at().Mode
	if !st.Linked || mode != safeModeHub && mode != safeModeLocal {
		return v, false
	}
	v = safePlaceView{Place: mode, Chosen: s.From == fromPerson, Left: []safeLeft{}}
	served := s.Installation != nil && s.Installation.Value == hubproto.ValueHub && s.Installation.Reason != hubproto.ReasonNotServed
	lineWords := locale.Pick("The line "+s.Variable+"="+s.Value+" of this machine decides where its safe is. Without the line you could choose here.",
		"Где сейф этой машины, решает строка "+s.Variable+"="+s.Value+" в её настройках. Без этой строки выбирать можно было бы здесь.")
	switch {
	case mode == safeModeHub && s.Line:
		v.State, v.Message = safeByLine, lineWords
	case mode == safeModeHub:
		v.State = safeOnHub
		v.Message = locale.Pick("The safe of this machine is the hub's: your keys, API accounts, connections and MCP services are the same on all your machines.",
			"Сейф этой машины — сейф хаба: ключи, API-аккаунты, подключения и MCP-сервисы одинаковы на всех ваших машинах.")
		v.CanReturn = !(s.Applied && s.Installation.Locked)
	case !served && s.Installation != nil && s.Installation.From == hubproto.FromInstallation && s.Installation.Value == safeModeLocal:
		v.State, v.Message = safeNone, locale.Pick("The installation keeps the safe of this machine in its own file.", "Установка оставляет сейф этой машины в её файле.")
	case !served:
		v.State, v.Message = safeNone, locale.Pick("The hub keeps no safe for this machine, so its safe is its own file.",
			"Хаб не держит сейф для этой машины, поэтому её сейф — её собственный файл.")
	case s.Line:
		v.State, v.Message = safeByLine, lineWords
	case s.Why == whyRefused:
		v.State, v.Message = safeBlocked, locale.Pick(hubDefaultsEnv+" on this machine refuses the hub's safe.", hubDefaultsEnv+" на этой машине отказывается от сейфа хаба.")
	case s.NeedsLine != "":
		v.State, v.Message = safeBlocked, locale.Pick("This machine is run by its own cluster. Its operator lets the hub's safe through with "+s.NeedsLine+"=on.",
			"Этой машиной управляет её кластер. Её администратор разрешает сейф хаба строкой "+s.NeedsLine+"=on.")
	default:
		v.State, v.CanMove = safeOffer, true
		v.Message = locale.Pick("The safe of this machine is its own file: the keys, API accounts, connections and MCP services you add here do not reach your other machines, and theirs do not come here.",
			"Сейф этой машины — её собственный файл: ключи, API-аккаунты, подключения и MCP-сервисы, добавленные здесь, не попадают на другие ваши машины, а их — сюда.")
	}
	return v, true
}

// view is known with, where the move is offered, the hub's own word on it: one that is away or too old takes the offer
// back and says why.
func (m *safeMover) view(ctx context.Context) *safePlaceView {
	v := m.known()
	if v != nil && v.Place == safeModeHub {
		_ = m.lookAtOwner(ctx)
		return m.known()
	}
	if v == nil || v.State != safeOffer && v.State != safeUnfinished {
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, safeAskHub)
	defer cancel()
	owner, err := agent.LocalSafe{DataDir: m.d.DataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")}.Who(ctx)
	if err != nil {
		v.State, v.CanMove = safeBlocked, false
		v.Message = moveWords(err).Error()
		return v
	}
	v.Handed = owner.Handed
	return v
}

// known is place with what stays, without a question to the hub.
func (m *safeMover) known() *safePlaceView {
	v, ok := m.place()
	if !ok {
		return nil
	}
	sf := safeFor(m.d)
	j := loadSafeMove(sf.dir)
	names := slices.Sorted(maps.Keys(j.Held))
	titles, _ := connectionsFor(m.d).Names()
	if v.Place == safeModeLocal && j.Step != stepReturned {
		names = nil // the hub's safe is not in use, so nothing stays out of it
	}
	for _, name := range names {
		h := j.Held[name]
		if !sf.store.Local.Has(name) {
			continue
		}
		if v.Place == safeModeHub && secrets.IsAppName(name) && !sf.store.Local.KeptApart(name) {
			continue // removed and put again: it is the same everywhere now
		}
		if h.Reason == heldMachine {
			if _, service := secrets.MCPCredential(name); !service && !strings.HasPrefix(name, "mcp-client-") {
				v.Stays++
			}
			continue
		}
		v.Left = append(v.Left, safeLeft{ID: name, Name: heldTitle(name, titles), Reason: h.Reason, Message: heldMessage(name, h), Choices: h.choices()})
		if v.Place == safeModeLocal {
			v.Left[len(v.Left)-1].Choices = []string{}
		}
	}
	v.Left = append(v.Left, servicesLeft(mcpFor(m.d), j.Person, v.Place == safeModeHub)...)
	if v.State != safeOffer {
		return &v
	}
	if j.Step == stepMoving {
		v.State = safeUnfinished
		v.Message += " " + locale.Pick("The move did not end last time: nothing here has changed, and the next press goes on from there.",
			"Прошлый перенос не закончился: здесь ничего не изменилось, следующее нажатие продолжит с того же места.")
	}
	return &v
}

// servicesLeft are the MCP services with another sign-in or address here than on the person's other machines, and, on a
// machine that went back to its file, those whose sign-in stays in the hub's safe.
func servicesLeft(ms *mcpconn.Service, person string, onHub bool) []safeLeft {
	var out []safeLeft
	for _, t := range ms.Twos(person) {
		l := safeLeft{ID: "mcp-" + t.ID, Name: t.Name, Reason: heldClash, Choices: []string{useHub}}
		if t.Here {
			l.Choices = []string{useHere, useHub}
		}
		wait := ""
		if t.Found {
			wait = locale.Pick(" Until then its sign-in is not renewed here: the other one may have followed it. If it did, only the other one works: take that one when in doubt.", " До этого вход здесь не продлевается: другой мог быть получен уже после него. Тогда работает только тот, другой: если сомневаетесь, выберите его.")
		}
		switch {
		case t.Going:
			l.Choices = []string{}
			l.Message = locale.Pick("You chose this machine's sign-in and address for all your machines, and the hub has not confirmed them yet. It is finished by itself when the hub answers; until then the sign-in is not renewed here.",
				"Вы выбрали вход и адрес этой машины для всех ваших машин, а хаб их ещё не подтвердил. Это закончится само, когда хаб ответит; до этого вход здесь не продлевается.")
		case onHub:
			l.Message = locale.Pick("Your other machines have another sign-in or address for this service. Neither is changed: each goes on with its own until you choose. This machine's would replace theirs on all your machines; theirs would be used here, and this machine's own would be removed.",
				"На других ваших машинах у этого сервиса другой вход или адрес. Ни один не изменён: пока вы не выберете, каждая пользуется своим. Вход этой машины заменит их на всех ваших машинах; их вход заменит здешний, а здешний удалится.") + wait
		default:
			l.Reason, l.Choices = heldDiffers, []string{}
			l.Message = locale.Pick("This machine uses its own sign-in and address for this service; your other machines have another one.", "У этого сервиса здесь свой вход и адрес; на других ваших машинах другой.")
			if t.Found {
				l.Message += locale.Pick(" It is not renewed here, since the other one may have followed it: sign in to the service again.", " Здесь он не продлевается: другой мог быть получен уже после него. Войдите в сервис заново.")
			}
		}
		out = append(out, l)
	}
	for _, x := range ms.InSafe() {
		out = append(out, safeLeft{ID: "mcp-" + x.ID, Name: x.Name, Reason: heldInHub, Choices: []string{},
			Message: locale.Pick("Its sign-in stays in the hub's safe and is used and renewed from there: a copy renewed apart would sign out your other machines. While the hub does not answer, the service may stop working until it does. To use the service without the hub, sign in to it again on this machine.",
				"Вход в него остаётся в сейфе хаба, используется и продлевается оттуда: копия, продлённая отдельно, прервала бы вход на других ваших машинах. Пока хаб не отвечает, сервис может не работать. Чтобы пользоваться им без хаба, войдите в него заново на этой машине.")})
	}
	return out
}

func heldTitle(name string, connections map[string]string) string {
	if id, ok := strings.CutPrefix(name, "conn-"); ok && connections[id] != "" {
		return connections[id]
	}
	if rest, ok := strings.CutPrefix(name, "app/"); ok {
		return strings.Replace(rest, "/", ": ", 1)
	}
	return name
}

func heldMessage(name string, h heldSecret) string {
	switch h.Reason {
	case heldClash:
		return locale.Pick("The hub has another value under this name. Neither is changed: this machine uses its own until you choose. This machine's value would replace the hub's on all your machines; the hub's would be used here in place of this machine's.",
			"В хабе под этим именем лежит другое значение. Ни одно не изменено: пока вы не выберете, эта машина пользуется своим. Значение этой машины заменит значение хаба на всех ваших машинах; значение хаба заменит здешнее только на этой машине.")
	case heldLimits:
		return locale.Pick("The hub has the same value, but for other projects or sites. This machine keeps its own limits until you choose. This machine's limits would replace the hub's on all your machines; the hub's would hold here in place of this machine's.",
			"В хабе то же значение, но для других проектов или сайтов. Пока вы не выберете, на этой машине действуют её ограничения. Ограничения этой машины заменят ограничения хаба на всех ваших машинах; ограничения хаба заменят здешние только на этой машине.")
	case heldPrivate:
		if secrets.IsAppName(name) && !h.OnHub {
			return locale.Pick("It was here before the machine became yours, so neither it nor what the app puts in its place is sent. If it is yours, remove it in the app's settings and put it again.",
				"Он был здесь до того, как машина стала вашей, поэтому ни он, ни то, чем его заменит приложение, никуда не отправляется. Если он ваш, удалите его в настройках приложения и положите заново.")
		}
		if h.OnHub {
			return locale.Pick("It was here before the machine became yours, and the hub has another value under this name. You can take the hub's.",
				"Он был здесь до того, как машина стала вашей, а в хабе под этим именем другое значение. Можно взять значение хаба.")
		}
		return locale.Pick("It was here before the machine became yours, so it is not sent. If it is yours, put its value again.",
			"Он был здесь до того, как машина стала вашей, поэтому никуда не отправлен. Если он ваш, положите значение заново.")
	case heldSignIn:
		return locale.Pick("It holds the sign-in of a Claude subscription, which never leaves its machine.", "В нём вход по подписке Claude, он не покидает свою машину.")
	case heldAccount:
		return locale.Pick("It is the key of an API account, and the hub has another key under this name. The sync of the accounts gives it a name of its own; until then this machine uses its own.",
			"Это ключ API-аккаунта, а в хабе под этим именем другой ключ. Синхронизация аккаунтов даст ему своё имя; до этого машина пользуется своим.")
	case heldUnread:
		return locale.Pick("This machine's file does not open it any more. Put its value again.", "Файл этой машины его больше не открывает. Положите значение заново.")
	case heldNoLimits:
		return locale.Pick("It is limited to some projects or sites, and this hub is too old to keep the limits.", "Он разрешён только части проектов или сайтов, а этот хаб слишком старый и не хранит ограничения.")
	case heldTooLarge:
		return locale.Pick("It is too large for the hub's safe.", "Он слишком большой для сейфа хаба.")
	case heldDiffers:
		return locale.Pick("This machine uses the value of its own file again; the hub keeps another one.", "Машина снова пользуется значением из своего файла; в хабе осталось другое.")
	}
	return locale.Pick("The hub did not take it. It works here as before.", "Хаб его не принял. Здесь он работает как раньше.")
}

// moveWords is what an error of the hub's safe means for a move.
func moveWords(err error) error {
	var stop *safeStop
	switch {
	case errors.As(err, &stop):
		return err
	case errors.Is(err, secrets.ErrWhoUnknown):
		return stopMove("older-hub", locale.Pick("The hub or the machine agent is of an earlier version and cannot say whose machine this is. Update it, then move the safe.",
			"Хаб или агент машины старой версии и не может сказать, чья это машина. Обновите его, затем переносите сейф."))
	case errors.Is(err, errSafeBudget):
		return stopMove("unfinished", locale.Pick("Not everything was copied in one go. Nothing here has changed. Press again: it goes on from there.",
			"За один раз скопировалось не всё. Здесь ничего не изменилось. Нажмите ещё раз: перенос продолжится с того же места."))
	case agent.SafeCode(err) == hubproto.CodePersonChanged:
		return stopMove("person-changed", locale.Pick("The machine has another owner by now. Look at the page again.", "У машины уже другой владелец. Откройте страницу заново."))
	case agent.SafeCode(err) == "" && secrets.ReasonOf(err) == secrets.ReasonUnavailable:
		return stopMove("away", locale.Pick("The hub does not answer. Nothing here has changed; try again when it does.", "Хаб не отвечает. Здесь ничего не изменилось; повторите, когда он ответит."))
	case secrets.ReasonOf(err) == secrets.ReasonUnavailable:
		_, words := hubSyncWords(err, "")
		return stopMove("away", words)
	case secrets.ReasonOf(err) == secrets.ReasonDenied:
		_, words := hubSyncWords(err, "")
		return stopMove("refused", words)
	}
	agent.Log("warn", "safe: the move failed", agent.F{K: "error", V: err.Error()})
	return stopMove("failed", locale.Pick("It did not work, and nothing here has changed. Try again.", "Не получилось, здесь ничего не изменилось. Попробуйте ещё раз."))
}

// remote is the hub's safe: the one in use, or, before the switch, one made for the move.
func (m *safeMover) remote(sf *safe) *secrets.Remote {
	if r, ok := sf.store.Server().(*secrets.Remote); ok && sf.at().Mode == safeModeHub {
		return r
	}
	return hubRemote(os.Getenv, sf.dir, m.d.DataDir)
}

// passing is one look at every secret of the file against the hub.
type passing struct {
	j       *safeMove
	local   *secrets.Store
	hub     *secrets.Remote
	names   map[string]bool // the hub's
	owner   secrets.Owner
	handed  bool
	account map[string]bool // the API accounts' own keys
	onHub   bool            // the hub's safe is in use already
	until   time.Time
	shared  map[string]bool // the apps' secrets that are one with the hub's already
	// join are the apps' secrets the hub has the same value of, part the ones that stay apart. They come into force at the
	// end of the look (settle): one that was cut short leaves no word on the apps' secrets behind.
	join map[string]string
	part []string
	// two are the MCP services the hub has other credentials of. alone are those no other machine of the person has, lone the
	// ones whose credentials on the hub were a leftover of this machine and went.
	two, lone []string
	alone     map[string]bool
}

// ours says whether a secret was put since the machine is this person's.
func (p *passing) ours(v secrets.View) bool {
	return !p.handed || p.owner.Since > 0 && v.CreatedAt > p.owner.Since
}

// run settles the entries that want says; an error is one that stops them all, and what was done stands.
func (p *passing) run(entries []secrets.View, want func(secrets.View) bool) error {
	for _, v := range entries {
		if !want(v) {
			continue
		}
		if at := p.j.Same[v.Name]; p.onHub && at != 0 && at >= v.UpdatedAt {
			continue // it went already, and the hub's has been the one in use since: another value there is a newer one
		}
		if p.shared[v.Name] {
			delete(p.j.Held, v.Name)
			continue // the same for an app's secret, which takes the hub's value by itself
		}
		if time.Now().After(p.until) {
			return errSafeBudget
		}
		var err error
		if secrets.IsAppName(v.Name) {
			err = p.app(v)
		} else {
			err = p.plain(v)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (p *passing) same(name string) {
	delete(p.j.Held, name)
	delete(p.j.Taken, name)
	p.j.Same[name] = time.Now().UnixMilli()
}

// service looks at the credentials of an MCP service: they go with the list of the services, so here they are only
// compared with what the hub has under the name already. What it has of a service no other machine knows is what this one
// left there before it went back to its file: that is spent or will be, and the file's, which are in use, are the ones.
func (p *passing) service(name, id string) error {
	value, v, err := p.local.Peek(name)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return nil
	}
	_, inUse := p.j.Held[name]
	p.j.hold(name, heldMachine, p.names[name])
	if err != nil || !p.names[name] || !p.ours(v) {
		return nil
	}
	if p.alone[id] && (inUse || !p.onHub) {
		if err := p.hub.Remove(name); err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
			return err
		}
		delete(p.names, name)
		p.j.hold(name, heldMachine, false)
		p.lone = append(p.lone, id)
		return nil
	}
	switch theirs, _, err := p.hub.Peek(name); {
	case err != nil && !secrets.OfOne(err):
		return err
	case err != nil:
	case theirs == value:
		p.same(name)
	default:
		p.two = append(p.two, id)
	}
	return nil
}

func (p *passing) plain(v secrets.View) error {
	name := v.Name
	if id, ok := secrets.MCPCredential(name); ok {
		return p.service(name, id)
	}
	value, v, err := p.local.Peek(name)
	switch secrets.ReasonOf(err) {
	case secrets.ReasonNotFound:
		return nil // removed meanwhile
	default:
		if err != nil && p.names[name] {
			delete(p.j.Held, name) // the hub's opens, and the file's is no use to anybody
			return nil
		}
		if err != nil {
			p.j.hold(name, heldUnread, false)
			return nil
		}
	}
	if !p.names[name] {
		switch {
		case secrets.MachineBound(name):
			p.j.hold(name, heldMachine, false)
			return nil
		case !p.ours(v):
			p.j.hold(name, heldPrivate, false)
			return nil
		case refuseSignIn(value) != nil:
			p.j.hold(name, heldSignIn, false)
			return nil
		case p.account[name] || secrets.IntegrationCredential(name):
			// It goes with its account or connection, or stays with it.
			delete(p.j.Held, name)
			return nil
		}
		err := p.hub.Copy(p.owner.Person, name, value, v)
		switch reason := secrets.ReasonOf(err); {
		case err == nil, reason == secrets.ReasonExists:
			p.names[name] = true
		case !secrets.OfOne(err):
			return err
		default:
			p.j.hold(name, map[string]string{secrets.ReasonNoLimits: heldNoLimits, secrets.ReasonTooLarge: heldTooLarge}[reason], false)
			if p.j.Held[name].Reason == "" {
				p.j.hold(name, heldFailed, false)
			}
			return nil
		}
	}
	// What the hub has is read back, also after the copy: only a value that was seen there counts as moved.
	theirs, tv, err := p.hub.Peek(name)
	switch {
	case secrets.ReasonOf(err) == secrets.ReasonNotFound && err != nil:
		// Removed on another machine this very moment, or nothing the safe can read.
		p.j.hold(name, heldFailed, false)
		return nil
	case err != nil && !secrets.OfOne(err):
		return err
	case err == nil && theirs == value && secrets.SameLimits(v, tv):
		p.same(name)
		return nil
	case p.j.Taken[name] != 0 && p.j.Taken[name] >= v.UpdatedAt:
		return nil
	case secrets.MachineBound(name):
		p.j.hold(name, heldMachine, true)
	case !p.ours(v):
		p.j.hold(name, heldPrivate, true)
	case refuseSignIn(value) != nil:
		p.j.hold(name, heldSignIn, true)
	case p.account[name]:
		p.j.hold(name, heldAccount, true)
	case err == nil && theirs == value:
		p.j.hold(name, heldLimits, true)
	default:
		p.j.hold(name, heldClash, true)
	}
	return nil
}

func (p *passing) app(v secrets.View) error {
	name := v.Name
	if !secrets.ValidAppName(name) {
		return nil
	}
	hold := func(reason string, onHub bool) error {
		p.j.hold(name, reason, onHub)
		p.part = append(p.part, name)
		return nil
	}
	value, v, err := p.local.Peek(name)
	if err != nil {
		if secrets.ReasonOf(err) == secrets.ReasonNotFound {
			return nil
		}
		return hold(heldUnread, false)
	}
	theirs, err := p.hub.ReadApp(p.owner.Person, name)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		switch {
		case !p.ours(v):
			return hold(heldPrivate, false)
		case refuseSignIn(value) != nil:
			return hold(heldSignIn, false)
		}
		if err := p.hub.CopyApp(p.owner.Person, name, value); err != nil && secrets.ReasonOf(err) != secrets.ReasonExists {
			if !secrets.OfOne(err) {
				return err
			}
			return hold(heldFailed, false)
		}
		theirs, err = p.hub.ReadApp(p.owner.Person, name)
	}
	switch {
	case err != nil && !secrets.OfOne(err):
		return err
	case err == nil && theirs == value:
		p.same(name)
		p.join[name] = value
		return nil
	case !p.ours(v):
		return hold(heldPrivate, true)
	case refuseSignIn(value) != nil:
		return hold(heldSignIn, true)
	}
	return hold(heldClash, true)
}

// settle puts what the look found of the apps' secrets in force.
func (p *passing) settle() error {
	defer func() { p.join, p.part = map[string]string{}, nil }()
	for name, value := range p.join {
		ok, err := p.local.JoinApp(name, value)
		if err != nil {
			return err
		}
		if !ok && p.local.Has(name) { // the app put another one meanwhile
			p.j.hold(name, heldClash, true)
			p.part = append(p.part, name)
		}
	}
	return p.local.PartApps(p.part...)
}

// allowed asks the hub whose machine this is and the machine's own policy whether it may send keys at all.
func allowed(hub *secrets.Remote) (secrets.Owner, error) {
	owner, err := hub.Who()
	if err != nil {
		return owner, err
	}
	// The kill switch and policy.toml speak of the person's lists before anything reaches the hub (agent.recordRefused):
	// a machine that may not send a list may not send every key it has either.
	_, err = hub.ReadSys(owner.Person, secrets.SysProviders)
	if code := agent.SafeCode(err); code == agent.SafeKillSwitch || code == agent.SafePolicy {
		return owner, err
	}
	return owner, nil
}

// toHub is the move. It may be pressed again at any time: what is there already is only compared.
func (m *safeMover) toHub() error {
	end, err := m.begin()
	if err != nil {
		return err
	}
	defer end()
	v, ok := m.place()
	if !ok || !v.CanMove && v.State != safeOnHub {
		if !ok {
			v.Message = locale.Pick("This machine is in no hub with a safe.", "Эта машина не подключена к хабу с сейфом.")
		}
		return stopMove(v.State, v.Message)
	}
	sf := safeFor(m.d)
	hub := m.remote(sf)
	owner, err := allowed(hub)
	if err != nil {
		return moveWords(err)
	}
	j := loadSafeMove(sf.dir)
	if v.State == safeOnHub && j.Person != "" && j.Person != owner.Person {
		if j, err = m.handOver(sf, hub, owner); err != nil {
			return moveWords(err)
		}
	}
	handed := owner.Handed || j.Handed
	if j.Person != owner.Person {
		j = &safeMove{Version: 1, Handed: handed || j.Person != "", Held: map[string]heldSecret{}, Same: map[string]int64{}, Taken: map[string]int64{}}
	} else if j.Step == stepReturned {
		// A new move compares everything anew.
		j.Held, j.Same, j.Taken, j.Common = map[string]heldSecret{}, map[string]int64{}, map[string]int64{}, nil
	}
	j.Person, j.Handed = owner.Person, handed || j.Handed
	onHub := v.State == safeOnHub
	if !onHub {
		j.Step = stepMoving
	}
	if err := j.save(sf.dir); err != nil {
		return moveWords(err)
	}
	account, err := extProvidersFor(m.d).OwnKeys()
	if err != nil {
		return moveWords(err)
	}
	began := time.Now()
	p := &passing{j: j, local: sf.store.Local, hub: hub, owner: owner, handed: j.Handed, account: account, onHub: onHub, until: began.Add(safeMoveBudget),
		join: map[string]string{}}
	ms := mcpFor(m.d)
	if p.alone, err = aloneServices(ms, hub, owner.Person); err != nil {
		return moveWords(err)
	}
	seen := map[string]int64{}
	pass := func() error {
		names, err := hub.Names()
		if err != nil {
			return err
		}
		p.names, p.shared = maps.Clone(names), map[string]bool{}
		if p.onHub {
			for _, n := range sf.store.Local.SharedApps() {
				p.shared[n] = true
			}
		}
		entries, err := sf.store.Local.Entries()
		if err != nil {
			return err
		}
		here := map[string]bool{}
		for _, e := range entries {
			here[e.Name] = true
		}
		maps.DeleteFunc(j.Held, func(n string, _ heldSecret) bool { return !here[n] })
		err = p.run(entries, func(v secrets.View) bool { at, ok := seen[v.Name]; return !ok || at != v.UpdatedAt })
		for _, e := range entries {
			seen[e.Name] = e.UpdatedAt
		}
		if err == nil || p.onHub {
			err = errors.Join(err, p.settle())
		}
		if err == nil {
			err = errors.Join(ms.Differ(p.two), ms.Lone(p.lone))
			p.two, p.lone = nil, nil
		}
		if p.onHub {
			err = errors.Join(err, joinServices(ms, j, sf.store.Local))
		}
		return errors.Join(err, j.save(sf.dir))
	}
	if err := pass(); err != nil {
		agent.Log("warn", "safe: the move to the hub stopped", agent.F{K: "error", V: err.Error()})
		return moveWords(err)
	}
	// The names that stay are known before the hub's are looked at for the first time.
	if err := m.settle(sf, j); err != nil {
		return moveWords(err)
	}
	if !onHub {
		if err := m.choose(sf, safeModeHub); err != nil {
			return err
		}
		j.renewed(sf.store.Local)
		p.onHub = true
		if err := joinServices(ms, j, sf.store.Local); err != nil {
			agent.Log("warn", "safe: the MCP services were not all joined with the hub's", agent.F{K: "error", V: err.Error()})
		}
	}
	j.Step = stepMoved
	// What was put into the file between the look at it and the switch.
	if err := pass(); err != nil {
		agent.Log("warn", "safe: the last look after the move failed", agent.F{K: "error", V: err.Error()})
	}
	agent.Log("info", "safe: moved to the hub", agent.F{K: "same", V: len(j.Same)}, agent.F{K: "held", V: len(j.Held)})
	return m.settle(sf, j)
}

// aloneServices are the MCP services of this machine that no other one of the person has.
func aloneServices(ms *mcpconn.Service, hub *secrets.Remote, person string) (map[string]bool, error) {
	record, err := hub.ReadSys(person, secrets.SysMCP)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonUnavailable {
		return nil, err
	}
	// A hub that keeps no list, or refuses it, has none of this machine's services on it.
	ids, err := ms.AloneBeside(record)
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, err
}

// joinServices makes the MCP services whose credentials the hub has the same of one with the hub's: the file's copy goes,
// or a later renewal would leave a spent one behind.
func joinServices(ms *mcpconn.Service, j *safeMove, local *secrets.Store) error {
	var ids []string
	for name := range j.Same {
		if id, ok := secrets.MCPCredential(name); ok {
			ids = append(ids, id)
		}
	}
	err := ms.Joined(j.Person, ids)
	for _, id := range ids {
		if name := "mcp-" + id; !local.Has(name) {
			delete(j.Same, name)
		}
	}
	return err
}

// choose keeps the person's word on the place and puts it in force.
func (m *safeMover) choose(sf *safe, place string) error {
	was, had := personSafe(m.d.DataDir)
	if err := appstore.WriteFileAtomic(personSafeFile(m.d.DataDir), []byte(place+"\n")); err != nil {
		return moveWords(err)
	}
	defaultsOf(m.d.DataDir).apply()
	if sf.at().Mode == place {
		return nil
	}
	// Something came in between (a locked value of the installation): the word is not kept for later.
	if had {
		_ = appstore.WriteFileAtomic(personSafeFile(m.d.DataDir), []byte(was+"\n"))
	} else {
		_ = os.Remove(personSafeFile(m.d.DataDir))
	}
	defaultsOf(m.d.DataDir).apply()
	return stopMove("failed", locale.Pick("The settings of this machine changed meanwhile, so its safe stayed where it was.", "Настройки машины тем временем изменились, поэтому её сейф остался на месте."))
}

// toLocal is the way back: what this machine uses from the hub and its file lacks comes into the file, and the file is
// the safe again. The hub keeps everything but the credentials of an MCP service no other machine has. anyway goes back
// although the hub does not answer: what only it has stays there, out of this machine's reach. The sign-ins of the MCP
// services the person's other machines have too are not copied: a refresh token that is good once would be spent twice
// (mcpconn.SetLeased).
func (m *safeMover) toLocal(anyway bool) error {
	end, err := m.begin()
	if err != nil {
		return err
	}
	defer end()
	v, ok := m.place()
	if !ok || !v.CanReturn {
		if ok && v.State == safeOnHub {
			v.Message = locale.Pick("The installation keeps the safe of this machine on the hub.", "Установка держит сейф этой машины в хабе.")
		}
		return stopMove(v.State, v.Message)
	}
	sf := safeFor(m.d)
	hub := m.remote(sf)
	j := loadSafeMove(sf.dir)
	ms := mcpFor(m.d)
	defer ms.Still()() // no service becomes a shared one meanwhile
	mine := map[string]bool{}
	conns, err := connectionsFor(m.d).Names()
	for id := range conns {
		mine["conn-"+id] = true
	}
	alone, merr := ms.Alone()
	for _, id := range alone {
		mine["mcp-"+id] = true
	}
	if err = errors.Join(err, merr); err != nil && !anyway {
		return moveWords(err)
	}
	if owner, err := hub.Who(); err == nil && owner.Person != j.Person {
		// What was seen equal was so in another person's safe: nothing of the file is written over on its word.
		if j.Person == "" {
			j.Same, j.Taken = map[string]int64{}, map[string]int64{}
		} else if theirs, err := m.handOver(sf, hub, owner); err == nil {
			j = theirs
		} else if !anyway {
			return moveWords(err)
		}
	}
	until := time.Now().Add(safeMoveBudget)
	began := time.Now().UnixMilli()
	// The names whose value of the file is in use again, while the hub has another. They are written down after the
	// switch: until then the hub's are the ones in use.
	differ := map[string]bool{}
	// What came into the file until it stopped is a copy, and no secret of the machine's own.
	stay := func(err error) error {
		logUnsaved(m.settle(sf, j))
		return moveWords(err)
	}
	if err := pullSafe(sf, hub, j, mine, differ, 0, until); err != nil {
		if !anyway {
			return stay(err)
		}
		for _, name := range j.apart(sf.store.Local) {
			differ[name] = true
		}
	}
	if err := m.choose(sf, safeModeLocal); err != nil {
		return stay(err)
	}
	// An app's secret the person took the hub's of: the machine's own is in use again.
	returned, rerr := sf.store.Local.ReturnApps()
	for _, name := range returned {
		differ[name] = true
	}
	// What was put on the hub between the look at it and the switch.
	if !anyway {
		if err := pullSafe(sf, hub, j, mine, differ, began, until); err != nil {
			agent.Log("warn", "safe: the last look after the way back failed", agent.F{K: "error", V: err.Error()})
		}
	}
	// The credentials of a service no other machine has are in the file by now. The hub's would be spent with the first
	// renewal here, and lie in wait for the next time its safe is this machine's.
	lone, lerr := aloneServices(ms, hub, j.Person)
	if lerr != nil {
		agent.Log("warn", "safe: the services no other machine has were not looked at", agent.F{K: "error", V: lerr.Error()})
	}
	for id := range lone {
		name := "mcp-" + id
		if j.Same[name] == 0 || differ[name] || !sf.store.Local.Has(name) {
			continue
		}
		if err := hub.Remove(name); err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
			agent.Log("warn", "safe: the credentials of a service stayed on the hub as well", agent.F{K: "error", V: err.Error()})
		}
	}
	j.Held = map[string]heldSecret{}
	for name := range differ {
		j.hold(name, heldDiffers, true)
	}
	j.Common = maps.Clone(j.Same)
	maps.DeleteFunc(j.Common, func(name string, _ int64) bool { return differ[name] })
	j.Step, j.Same, j.Taken = stepReturned, map[string]int64{}, map[string]int64{}
	sf.store.SetPlaces(nil, nil)
	agent.Log("info", "safe: back in this machine's file", agent.F{K: "differ", V: len(j.Held)})
	err = errors.Join(rerr, sf.store.Local.Alone(), j.save(sf.dir))
	// Which names of the file are not the hub's is written down by now: the services ask for it.
	if terr := ms.TendStill(); terr != nil {
		agent.Log("warn", "safe: the keys of the MCP services come later", agent.F{K: "error", V: terr.Error()})
	}
	return err
}

// pullSafe brings from the hub what the file lacks, and says in differ which names the file has another value of, one that
// was never on the hub. since, when not zero, looks only at names this machine put there after it and at names the file
// does not have. mine are the credentials of this machine's own connections and MCP services.
func pullSafe(sf *safe, hub *secrets.Remote, j *safeMove, mine map[string]bool, differ map[string]bool, since int64, until time.Time) error {
	names, err := hub.Names()
	if err != nil {
		return err
	}
	local := sf.store.Local
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if h, held := j.Held[name]; (held || differ[name]) && local.Has(name) {
			if h.differs() {
				differ[name] = true // nobody chose: it goes on being another one than the hub's
			}
			continue
		}
		if _, service := secrets.MCPCredential(name); service && !mine[name] {
			continue // shared with the person's other machines, or of no service of this one
		}
		if time.Now().After(until) {
			return errSafeBudget
		}
		value, v, err := hub.Peek(name)
		if err != nil {
			if secrets.OfOne(err) {
				continue
			}
			return err
		}
		// The credentials of an integration of another machine are no use here.
		if (secrets.IntegrationCredential(name) || secrets.MachineBound(name)) && !mine[name] && v.UpdatedAt == 0 && v.LastUsedAt == 0 {
			continue
		}
		own, mv, err := local.Peek(name)
		switch {
		case err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound && secrets.ReasonOf(err) != secrets.ReasonKeyLost:
			return err
		case err == nil && since > 0 && v.UpdatedAt < since:
			continue
		case err == nil && own == value:
			if !secrets.SameLimits(mv, v) {
				// The limits in force go on being the ones in force.
				if _, err := local.Metadata(name, v.Origins, v.Projects); err != nil {
					return err
				}
			}
		case err == nil && since == 0 && (j.Same[name] == 0 || mv.UpdatedAt > j.Same[name]):
			// The file has a value that was never on the hub: it is the machine's own again, and both are kept.
			differ[name] = true
			continue
		default:
			if err := local.Restore(name, value, v); err != nil {
				return err
			}
		}
		j.Same[name] = time.Now().UnixMilli()
		if err := j.save(sf.dir); err != nil {
			return err
		}
	}
	for _, full := range local.SharedApps() {
		// The shared value wins for an app's secret both places have (secrets.Store.RevealApp).
		value, err := hub.ReadApp(j.Person, full)
		if err != nil && !secrets.OfOne(err) {
			return err
		}
		if mine, _, lerr := local.Peek(full); err == nil && (lerr != nil || mine != value) {
			if err := local.FollowApp(full, value); err != nil {
				return err
			}
		}
	}
	return nil
}

// decide is the person's word on one name that both places have: here puts this machine's value on the hub, over the one
// there, hub makes this machine use the hub's. The file keeps its own value either way, an app's one aside (TakeApp).
func (m *safeMover) decide(name, use string) error {
	end, err := m.begin()
	if err != nil {
		return err
	}
	defer end()
	sf := safeFor(m.d)
	j := loadSafeMove(sf.dir)
	if !slices.Contains(m.choices(j, name), use) || sf.at().Mode != safeModeHub {
		return stopMove("not-held", locale.Pick("There is nothing to choose for this name any more.", "Для этого имени выбирать уже нечего."))
	}
	hub := m.remote(sf)
	owner, err := allowed(hub)
	if err != nil {
		return moveWords(err)
	}
	if owner.Person != j.Person {
		first := j.Person == ""
		if j, err = m.meet(sf, hub, owner); err != nil {
			return moveWords(err)
		}
		if use == useHub && j.Taken[name] != 0 {
			return nil // the new owner's is in use by the handover itself
		}
		if !first || !slices.Contains(m.choices(j, name), use) {
			return stopMove("person-changed", locale.Pick("The machine has another owner by now, so this was not done. Open the page again: it lists what stays.",
				"У машины уже другой владелец, поэтому ничего не сделано. Откройте страницу заново: на ней видно, что остаётся."))
		}
	}
	if id, service := secrets.MCPCredential(name); service {
		if err := mcpFor(m.d).Choose(id, use == useHere); err != nil {
			return chooseWords(err)
		}
		delete(j.Held, name)
		if err := m.settle(sf, j); err != nil {
			return moveWords(err)
		}
		agent.Log("info", "safe: the person chose one of two values", agent.F{K: "name", V: name}, agent.F{K: "use", V: use})
		return nil
	}
	if use == useHere {
		err = m.decideHere(sf, hub, owner, name)
	} else {
		err = m.decideHub(sf, hub, owner, name)
	}
	if err != nil {
		return moveWords(err)
	}
	delete(j.Held, name)
	if now := time.Now().UnixMilli(); use == useHere {
		j.Same[name] = now
	} else {
		j.Taken[name] = now
	}
	if err := m.settle(sf, j); err != nil {
		return moveWords(err)
	}
	sf.forget(name)
	agent.Log("info", "safe: the person chose one of two values", agent.F{K: "name", V: name}, agent.F{K: "use", V: use})
	return nil
}

// choices are the sides the person may take for a name: one of the file's, or an MCP service's credentials.
func (m *safeMover) choices(j *safeMove, name string) []string {
	if _, service := secrets.MCPCredential(name); !service {
		return j.Held[name].choices()
	}
	for _, l := range servicesLeft(mcpFor(m.d), j.Person, true) {
		if l.ID == name && l.Reason == heldClash {
			return l.Choices
		}
	}
	return nil
}

// chooseWords is why the choice between two values of an MCP service was not done.
func chooseWords(err error) error {
	switch {
	case errors.Is(err, mcpconn.ErrNoChoice):
		return stopMove("not-held", locale.Pick("There is nothing to choose for this name any more.", "Для этого имени выбирать уже нечего."))
	case errors.Is(err, mcpconn.ErrNotFound):
		return stopMove("not-held", locale.Pick("Your other machines have no such service any more, so this machine goes on using its own.", "На других ваших машинах этого сервиса уже нет, поэтому машина пользуется своим."))
	case errors.Is(err, mcpconn.ErrStaysHere):
		return stopMove("refused", locale.Pick("What this machine has for the service works only here, or names a secret of the safe that is another one on your other machines. Choose for that secret first.",
			"То, что эта машина хранит для сервиса, работает только здесь или ссылается на секрет сейфа, который на других ваших машинах другой. Сначала выберите значение этого секрета."))
	case errors.Is(err, mcpconn.ErrHeld):
		return stopMove("refused", locale.Pick("This version of harnessly cannot use what your other machines have for the service. Update this machine.", "Эта версия harnessly не может использовать то, что есть для сервиса на других ваших машинах. Обновите эту машину."))
	case errors.Is(err, mcpconn.ErrOlderHub):
		_, words := mcpSyncWords(err)
		return stopMove("older-hub", words)
	case errors.Is(err, mcpconn.ErrChooseAgain):
		return stopMove("not-held", locale.Pick("Your other machines got another sign-in or address for the service meanwhile, so this was not done. Open the page again and choose.",
			"На других ваших машинах тем временем появился другой вход или адрес этого сервиса, поэтому ничего не сделано. Откройте страницу заново и выберите."))
	case errors.Is(err, mcpconn.ErrRecord), errors.Is(err, mcpconn.ErrRecordNewer), errors.Is(err, mcpconn.ErrRecordFull), errors.Is(err, mcpconn.ErrUnreadable):
		_, words := mcpSyncWords(err)
		return stopMove("failed", words)
	case errors.Is(err, mcpconn.ErrChoiceWaits):
		return stopMove("unfinished", locale.Pick("The hub stopped answering while this machine's sign-in was on its way, so it may be there already. It is finished by itself when the hub answers; until then the sign-in is not renewed here.",
			"Хаб перестал отвечать, пока вход этой машины был в пути, поэтому он мог уже дойти. Это закончится само, когда хаб ответит; до этого вход здесь не продлевается."))
	}
	return moveWords(err)
}

func (m *safeMover) decideHere(sf *safe, hub *secrets.Remote, owner secrets.Owner, name string) error {
	// A value put while the other one went up is the one to go: a few looks are enough for an app that renews its token.
	for range 3 {
		value, v, err := sf.store.Local.Peek(name)
		if err != nil {
			return err
		}
		if refuseSignIn(value) != nil {
			return stopMove("refused", heldMessage(name, heldSecret{Reason: heldSignIn}))
		}
		if secrets.IsAppName(name) {
			if err := hub.WriteApp(owner.Person, name, value); err != nil {
				return err
			}
			if ok, err := sf.store.Local.JoinApp(name, value); ok || err != nil {
				return err
			}
			continue
		}
		if err := hub.Replace(owner.Person, name, value, v); secrets.ReasonOf(err) == secrets.ReasonNoLimits && err != nil {
			return stopMove("refused", heldMessage(name, heldSecret{Reason: heldNoLimits}))
		} else if err != nil {
			return err
		}
		if now, _, err := sf.store.Local.Peek(name); err == nil && now == value {
			return nil
		}
	}
	return stopMove("busy", locale.Pick("The value on this machine keeps changing. Try again in a moment.", "Значение на этой машине всё время меняется. Попробуйте ещё раз чуть позже."))
}

func (m *safeMover) decideHub(sf *safe, hub *secrets.Remote, owner secrets.Owner, name string) error {
	gone := stopMove("not-held", locale.Pick("The hub has no such secret any more, so this machine goes on using its own.", "В хабе этого секрета уже нет, поэтому машина пользуется своим."))
	if secrets.IsAppName(name) {
		value, err := hub.ReadApp(owner.Person, name)
		if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
			return gone
		}
		if err != nil {
			return err
		}
		return sf.store.Local.TakeApp(name, value)
	}
	_, _, err := hub.Peek(name)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return gone
	}
	return err
}

// ownerEvery is how often a machine with the hub's safe asks whose it is.
const ownerEvery = 5 * time.Minute

// watchOwner looks at the owner of a machine with the hub's safe until ctx ends, whether or not somebody opens its page.
func (m *safeMover) watchOwner(ctx context.Context) {
	t := time.NewTicker(ownerEvery)
	defer t.Stop()
	for {
		_ = m.lookAtOwner(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// lookAtOwner asks the hub whose the machine is now, when its safe is the hub's, and hands the names that stay over to
// another person. A hub that does not answer changes nothing. Where a line of the machine chose the hub's safe for
// everything, only a machine that was moved is looked at.
func (m *safeMover) lookAtOwner(ctx context.Context) error {
	sf := safeFor(m.d)
	person := loadSafeMove(sf.dir).Person
	if sf.at().Mode != safeModeHub || person == "" && sf.build == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, safeAskHub)
	defer cancel()
	owner, err := agent.LocalSafe{DataDir: m.d.DataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")}.Who(ctx)
	if err != nil || owner.Person == person {
		return err
	}
	end, err := m.begin()
	if err != nil {
		return err // the move that is going on asks by itself
	}
	defer end()
	if _, err = m.meet(sf, m.remote(sf), owner); err != nil {
		agent.Log("warn", "safe: the names of the former owner were not sorted", agent.F{K: "error", V: err.Error()})
	}
	return err
}

// owner is whose hub safe the apps' secrets of this machine go into (secrets.Store.AskOwner), asked of the hub until it
// was told once. From then on the hub refuses what is sent for a person who is not the owner any more, and lookAtOwner
// finds the new one.
func (m *safeMover) owner() (string, error) {
	sf := safeFor(m.d)
	person := loadSafeMove(sf.dir).Person
	if person != "" || sf.build == nil {
		return person, nil
	}
	if err := m.lookAtOwner(context.Background()); err != nil {
		return "", err
	}
	if person = loadSafeMove(sf.dir).Person; person == "" {
		return "", &secrets.Refusal{Reason: secrets.ReasonUnavailable, Err: errors.New("the hub's safe is not in use yet")}
	}
	return person, nil
}

// meet sorts the names that stay for the owner the hub names. A machine that got the hub's safe with no move, from the
// installation, is met for the first time: with a former owner it is a handed over one, else there is only the owner to
// write down.
func (m *safeMover) meet(sf *safe, hub *secrets.Remote, owner secrets.Owner) (*safeMove, error) {
	j := loadSafeMove(sf.dir)
	switch {
	case j.Person == owner.Person:
		return j, nil
	case j.Person == "" && (!owner.Handed && !j.Handed || sf.build == nil):
		j.Person = owner.Person
		return j, m.settle(sf, j)
	}
	return m.handOver(sf, hub, owner)
}

// handOver sorts the file of a machine whose safe was the hub's for one person and that is another's now. The former owner's choices are
// not the new one's: a name the new owner's safe has is the hub's from here on, with the file's own value standing by, and
// the rest is held as everything that was here before the machine became theirs. Nothing is sent. One that was cut short
// is made again from the start.
func (m *safeMover) handOver(sf *safe, hub *secrets.Remote, owner secrets.Owner) (*safeMove, error) {
	was := loadSafeMove(sf.dir)
	names, err := hub.Names()
	if err != nil {
		return nil, err
	}
	account, err := extProvidersFor(m.d).OwnKeys()
	if err != nil {
		return nil, err
	}
	local := sf.store.Local
	entries, err := local.Entries()
	if err != nil {
		return nil, err
	}
	j := &safeMove{Version: 1, Person: owner.Person, Handed: true, Step: stepMoved, Held: map[string]heldSecret{}, Same: map[string]int64{}, Taken: map[string]int64{}}
	for _, e := range entries {
		name := e.Name
		if owner.Since > 0 && e.CreatedAt > owner.Since {
			// The new owner's own, put here already.
			if h, held := was.Held[name]; held {
				j.Held[name] = h
			}
			continue
		}
		switch {
		case secrets.MachineBound(name):
			j.hold(name, heldMachine, names[name])
		case account[name] && names[name]:
			// The account goes to its own address with its own key, never with another one of the same name.
			j.hold(name, heldAccount, true)
		case secrets.ValidAppName(name):
			theirs, err := hub.ReadApp(owner.Person, name)
			if err != nil && !secrets.OfOne(err) {
				return nil, err
			}
			if err != nil {
				j.hold(name, heldPrivate, false)
				err = local.PartApps(name)
			} else {
				j.Taken[name] = time.Now().UnixMilli()
				err = local.TakeApp(name, theirs)
			}
			if err != nil {
				return nil, err
			}
		case names[name]:
			j.Taken[name] = time.Now().UnixMilli()
		default:
			j.hold(name, heldPrivate, false)
		}
	}
	if err := m.settle(sf, j); err != nil {
		return nil, err
	}
	for _, e := range entries {
		sf.forget(e.Name)
	}
	agent.Log("info", "safe: the machine has another owner, what was here before stays here", agent.F{K: "held", V: len(j.Held)})
	return j, nil
}

// forget drops what the connections remember of a secret that has another value from now on.
func (sf *safe) forget(name string) {
	connsMu.Lock()
	conns := sf.conns
	connsMu.Unlock()
	if conns != nil {
		conns.forget(name)
	}
}

// localAnyway is the value of the setting for the way back without the hub.
const localAnyway = safeModeLocal + ":anyway"

// safePlaceItem is the settings key safe.place.
func safePlaceItem(d deps) settingsctl.Item {
	m := safeMoverFor(d)
	hubWords := locale.Pick("the hub's safe: the keys of this machine are copied to your folder on the hub and appear on your other machines",
		"сейф хаба: ключи этой машины копируются в вашу папку в хабе и появляются на других ваших машинах")
	localWords := locale.Pick("this machine's own file", "собственный файл этой машины")
	one := func(v string) (name, use string, ok bool) {
		use, name, ok = strings.Cut(v, ":")
		return name, use, ok && (use == useHere || use == useHub)
	}
	return settingsctl.Item{Key: "safe.place", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindEnum,
		Title: locale.Pick("Where this machine keeps its safe", "Где эта машина хранит сейф"),
		Description: locale.Pick("With the hub's safe your keys, API accounts, connections and MCP services are the same on all your machines; the sign-ins of connectors and of Claude stay here. hub copies the keys of this machine to your folder on the hub: a name that is there with another value is changed in neither place and waits for your choice (here:NAME puts this machine's value on the hub, hub:NAME takes the hub's), the file stays. local goes back to the file and loses nothing, and a sign-in of an MCP service that your machines share goes on being used from the hub; local:anyway does it while the hub does not answer, without what only the hub has.",
			"С сейфом хаба ваши ключи, API-аккаунты, подключения и MCP-сервисы одинаковы на всех ваших машинах; входы коннекторов и Claude остаются здесь. hub копирует ключи этой машины в вашу папку в хабе: имя, под которым там другое значение, не меняется нигде и ждёт вашего выбора (here:ИМЯ кладёт в хаб значение этой машины, hub:ИМЯ берёт значение хаба), файл остаётся. local возвращает к файлу и ничего не теряет, а общий для ваших машин вход в MCP-сервис и дальше используется из хаба; local:anyway делает это, когда хаб не отвечает, без того, что есть только в хабе."),
		Shown: func() bool { _, ok := m.place(); return ok },
		Options: func() []settingsctl.Option {
			return []settingsctl.Option{{Value: safeModeHub, Label: hubWords}, {Value: safeModeLocal, Label: localWords}}
		},
		Free: func(v string) bool {
			if v == localAnyway {
				return true
			}
			name, use, ok := one(v)
			return ok && slices.Contains(m.choices(loadSafeMove(safeFor(d).dir), name), use)
		},
		Label: func(v string) string {
			switch v {
			case safeModeHub:
				return hubWords
			case safeModeLocal:
				return localWords
			case localAnyway:
				return localWords + locale.Pick(", without what only the hub has", ", без того, что есть только в хабе")
			}
			name, use, _ := one(v)
			if use == useHere {
				return name + locale.Pick(": this machine's value, on the hub and on all your machines", ": значение этой машины, в хабе и на всех ваших машинах")
			}
			return name + locale.Pick(": the hub's value on this machine", ": значение хаба на этой машине")
		},
		State: func() []string {
			// The catalog is listed often: the hub is not asked for it.
			if v := m.known(); v != nil {
				return v.lines()
			}
			return nil
		},
		Get: func() (string, error) { return safeFor(d).at().Mode, nil },
		Set: func(v string) error {
			switch v {
			case safeModeHub:
				return m.toHub()
			case safeModeLocal, localAnyway:
				return m.toLocal(v == localAnyway)
			}
			name, use, _ := one(v)
			return m.decide(name, use)
		},
	}
}

func safeMoveRoutes(d deps) []gate.Route {
	m := safeMoverFor(d)
	return []gate.Route{{
		Match: func(r *http.Request) bool { return pathIs(r, platformAPI+"/safe-place") },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if d.SessionOK == nil || !d.SessionOK(r) {
				secretJSON(w, http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
				return
			}
			if r.Method != http.MethodGet && sameorigin.Refuse(w, r) {
				return
			}
			switch r.Method {
			case http.MethodGet:
			case http.MethodPost:
				var in struct {
					To     string `json:"to"`
					Anyway bool   `json:"anyway"`
					Name   string `json:"name"`
					Use    string `json:"use"`
				}
				var err error
				switch ok := readSecretBody(r, &in); {
				case ok && in.To == safeModeHub:
					err = m.toHub()
				case ok && in.To == safeModeLocal:
					err = m.toLocal(in.Anyway)
				case ok && in.To == "" && in.Name != "":
					err = m.decide(in.Name, in.Use)
				default:
					err = stopMove("bad-request", locale.Pick("It did not work. Try again.", "Не получилось. Попробуйте ещё раз."))
				}
				if err != nil {
					code := "failed"
					var stop *safeStop
					if errors.As(moveWords(err), &stop) {
						code = stop.Code
						err = stop
					}
					secretJSON(w, http.StatusConflict, map[string]string{"error": code, "message": err.Error()})
					return
				}
			default:
				secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
				return
			}
			out := map[string]any{}
			if v := m.view(r.Context()); v != nil {
				out["safe"] = v
			}
			secretJSON(w, http.StatusOK, out)
		}),
	}}
}
