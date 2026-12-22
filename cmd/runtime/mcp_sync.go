package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/mcpconn"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// The MCP services of the person follow them with their sign-ins (docs/mcp-connections.md «On every machine of the
// person»): mcpconn.Service keeps this machine's list and the record in the hub's safe in step and renews a sign-in on
// one machine at a time; here is the way to that safe, the switch, its words and its settings key, sync.mcp. The routes
// are in routes_sync.go.

// mcpSyncEnv pins the sync of this machine: on or off. Anything else leaves it to the person.
const mcpSyncEnv = "RUNTIME_MCP_SYNC"

// mcpRenewed is the place of the renewed sign-ins the hub has not got yet, in this machine's file (secrets.Store).
const mcpRenewed = "mcp-renewed"

func mcpSwitch(d deps) followSwitch {
	return followSwitch{dataDir: d.DataDir, file: "mcp-sync", env: mcpSyncEnv}
}

// mcpRecord is the person's record of their MCP services in the hub's safe (sys/mcp of their folder), the way of the
// credentials between this machine's file and that folder, and the leases of the sign-ins.
type mcpRecord struct {
	remote *secrets.Remote
	safe   *secrets.Safe
	uses   *connSecrets
	// hub reads the shared credentials from the hub's safe alone, whatever this machine's file has.
	hub *connSecrets
	// back is set on a machine whose own safe is not the hub's any more: the data folder, where the names of the file
	// that are not the hub's are written down and where one sees whether the machine is in a hub at all.
	back string
}

// left says that this machine went back to its own safe and is in no hub any more. A link's file that is there and cannot
// be read is no word of that: a renewal kept for the others would stay here on it.
func (m mcpRecord) left() bool {
	if m.back == "" || defaultsNow(m.back).Linked {
		return false
	}
	for _, file := range machineFiles(m.back) {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func (m mcpRecord) forget(name string) {
	m.uses.forget(name)
	m.hub.forget(name)
}

var _ mcpconn.Keeper = mcpRecord{}

// mcpHubError keeps what the hub or the agent said, under the word the services know a refusal by.
func mcpHubError(err error) error {
	switch secrets.ReasonOf(err) {
	case secrets.ReasonDenied:
		return fmt.Errorf("%w: %w", mcpconn.ErrRefused, err)
	case secrets.ReasonLeaseLost:
		return fmt.Errorf("%w: %w", mcpconn.ErrLeaseLost, err)
	}
	return err
}

func (m mcpRecord) Who() (mcpconn.Owner, error) {
	if m.left() {
		return mcpconn.Owner{}, mcpconn.ErrLeft
	}
	o, err := m.remote.Who()
	if errors.Is(err, secrets.ErrWhoUnknown) || err == nil && !o.Leases {
		return mcpconn.Owner{}, mcpconn.ErrOlderHub
	}
	out := mcpconn.Owner{Person: o.Person, Handed: o.Handed}
	if o.Since > 0 {
		out.Since = time.UnixMilli(o.Since)
	}
	return out, mcpHubError(err)
}

func (m mcpRecord) ReadIndex(person string) (string, error) {
	v, err := m.remote.ReadSys(person, secrets.SysMCP)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return "", nil
	}
	return v, mcpHubError(err)
}

func (m mcpRecord) WriteIndex(person, v string) error {
	if len(v) > secrets.MaxValue {
		return mcpconn.ErrRecordFull
	}
	return mcpHubError(m.remote.WriteSys(person, secrets.SysMCP, v))
}

func (m mcpRecord) Kept() (map[string]bool, error) {
	names, err := m.remote.Names()
	return names, mcpHubError(err)
}

func (m mcpRecord) Read(name string) (string, error) {
	if m.left() {
		return "", mcpconn.ErrLeft
	}
	v, err := m.hub.Reveal(name)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return "", mcpconn.ErrNotFound
	}
	return v, mcpHubError(err)
}

// Common: a machine with the hub's safe uses the hub's secret of the name; one that went back has a copy of it in its
// file, unless the file's is written down as another one.
func (m mcpRecord) Common(name string) bool {
	switch ref, ok := secrets.ParseRef(name); {
	case !ok || ref.Kind == secrets.WhereLocal:
		return false
	case ref.Kind == secrets.WhereVault:
		return true
	case m.back != "":
		_, differs := loadSafeMove(filepath.Join(m.back, "secrets")).Held[name]
		return m.safe.Local.Has(name) && !differs
	}
	return !m.safe.Mine(name) && m.remote.Has(name)
}

func (m mcpRecord) Fresh(name string) (string, error) {
	if m.left() {
		return "", mcpconn.ErrLeft
	}
	m.forget(name)
	v, _, err := m.remote.Peek(name)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return "", mcpconn.ErrNotFound
	}
	return v, mcpHubError(err)
}

// Raise moves the credentials of one server into the hub's safe. The service has looked at them before: a sign-in of
// Claude never comes this far.
func (m mcpRecord) Raise(person, name string) error {
	m.forget(name)
	switch err := m.safe.Raise(person, name, name, "", nil); {
	case err == nil:
		// The safe has it: the file's copy would only stand in its shadow.
		_ = m.safe.Local.Remove(name)
		return nil
	case secrets.ReasonOf(err) == secrets.ReasonExists:
		return mcpconn.ErrTaken
	case secrets.OfOne(err):
		return fmt.Errorf("%w: %w", mcpconn.ErrHeld, err)
	default:
		return mcpHubError(err)
	}
}

func missingIsDone(err error) error {
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return nil
	}
	return err
}

func (m mcpRecord) Forget(name string) error {
	m.forget(name)
	return mcpHubError(missingIsDone(m.remote.Remove(name)))
}

func (m mcpRecord) Lease(person, name, holder string, force bool) (string, error) {
	state, err := m.remote.Lease(person, name, holder, force)
	return state, mcpHubError(err)
}

func (m mcpRecord) Swap(person, name, holder, value string) error {
	m.forget(name)
	err := m.remote.Swap(person, name, holder, value)
	m.forget(name) // a reader may have kept the old one meanwhile
	return mcpHubError(err)
}

func (m mcpRecord) Release(person, name, holder string) error {
	return mcpHubError(m.remote.Release(person, name, holder))
}

func (m mcpRecord) InFile(name string) bool { return m.safe.Local.Has(name) }

func (m mcpRecord) ReadFile(name string) (string, error) {
	v, _, err := m.safe.Local.Peek(name)
	return v, err
}

func (m mcpRecord) PutFile(name, value string) error {
	m.forget(name)
	_, _, err := m.safe.Local.Put(name, value)
	return err
}

func (m mcpRecord) DropFile(name string) error {
	m.forget(name)
	return missingIsDone(m.safe.Local.Remove(name))
}

func (m mcpRecord) Hold(id, value string) error {
	return m.safe.Local.PutIntegration(mcpRenewed, id, value)
}

func (m mcpRecord) Held(id string) (string, error) {
	if !m.safe.Local.Has(secrets.IntegrationName(mcpRenewed, id)) {
		return "", nil
	}
	return m.safe.Local.RevealIntegration(mcpRenewed, id)
}

func (m mcpRecord) Unhold(id string) error {
	return missingIsDone(m.safe.Local.RemoveIntegration(mcpRenewed, id))
}

// shareMCP gives the list of MCP services to the hub's safe, or keeps it on this machine when the safe is not there. The
// sign-ins that are in the hub's safe already stay there also then: the person's other machines renew them, and two that
// renew one apart lose it.
func shareMCP(s *mcpconn.Service, sf *safe, uses *connSecrets) {
	r, ok := sf.store.Server().(*secrets.Remote)
	inHub := ok && sf.at().Mode == safeModeHub
	if !inHub && !s.HasShared() {
		s.SetShared(nil)
		return
	}
	k := mcpRecord{remote: r, safe: sf.store, uses: uses}
	if !inHub {
		k.back = filepath.Dir(sf.dir)
		k.remote = hubRemote(os.Getenv, sf.dir, k.back)
	}
	k.hub = &connSecrets{store: k.remote, titleOf: uses.titleOf}
	if inHub {
		s.SetShared(k)
	} else {
		s.SetLeased(k)
	}
}

// mcpSyncView is the sync as the page and the CLI are told it; nil on a machine whose safe is not the hub's.
func mcpSyncView(d deps, ms *mcpconn.Service) *syncView {
	if safeFor(d).at().Mode != safeModeHub {
		return nil
	}
	st, sw := ms.SyncState(), mcpSwitch(d)
	out := &syncView{On: ms.Following(), Here: []syncLeft{}, Waiting: []syncLeft{}}
	if !st.At.IsZero() {
		out.At = st.At.UnixMilli()
	}
	_, out.Pinned = sw.pinned()
	for _, l := range st.Here {
		out.Here = append(out.Here, syncLeft{l.ID, l.Name, l.Reason, mcpLeftMessage(l, true)})
	}
	for _, l := range st.Waiting {
		out.Waiting = append(out.Waiting, syncLeft{l.ID, l.Name, l.Reason, mcpLeftMessage(l, false)})
	}
	switch {
	case !out.On && out.Pinned:
		out.State, out.Message = syncOff, pinnedWords(mcpSyncEnv)
	case !out.On:
		out.State, out.Message = syncOff, locale.Pick("Off: the MCP services of this machine and of your others change apart.", "Выключена: MCP-сервисы этой машины и остальных меняются отдельно.")
	case st.Err != nil:
		out.State, out.Message = mcpSyncWords(st.Err)
		if out.State == syncOlder && len(ms.SharedIDs()) > 0 {
			out.Message += " " + locale.Pick("Sign-ins that several of your machines already share are not renewed meanwhile: each stops when its present token runs out and goes on after the update. Signing in anew helps only for the life of one token.",
				"Входы, общие для нескольких ваших машин, до этого не продлеваются: каждый перестанет работать, когда истечёт его текущий токен, и заработает после обновления. Новый вход помогает только на срок одного токена.")
		}
	case st.At.IsZero():
		out.State, out.Message = syncStarting, locale.Pick("The first sync is on its way.", "Идёт первая синхронизация.")
	default:
		out.State, out.Message = syncOK, locale.Pick("On: your MCP services and their sign-ins are the same on all your machines.", "Включена: ваши MCP-сервисы и входы в них одинаковы на всех ваших машинах.")
	}
	return out
}

func mcpSyncWords(err error) (state, message string) {
	switch {
	case errors.Is(err, mcpconn.ErrOlderHub):
		return syncOlder, locale.Pick("The hub or the machine agent is of an earlier version and cannot keep two machines from renewing one sign-in at once. Until it is updated, the MCP services of this machine stay on it.",
			"Хаб или агент машины старой версии и не может проследить, чтобы две машины не продлевали один вход одновременно. До обновления MCP-сервисы этой машины остаются на ней.")
	case errors.Is(err, mcpconn.ErrRecordNewer):
		return syncFailure, locale.Pick("The list in the hub was written by a later version of harnessly. Update this machine.", "Список в хабе записан более новой версией harnessly. Обновите эту машину.")
	case errors.Is(err, mcpconn.ErrRecord):
		return syncFailure, locale.Pick("The list in the hub cannot be read, so nothing was changed.", "Список в хабе не читается, поэтому ничего не изменено.")
	case errors.Is(err, mcpconn.ErrRecordFull):
		return syncFailure, locale.Pick("Your list of MCP services is too large for the hub's safe, so the last changes stay on this machine. Remove the services you do not use.",
			"Список ваших MCP-сервисов не помещается в сейф хаба, поэтому последние изменения остались на этой машине. Удалите сервисы, которыми не пользуетесь.")
	case errors.Is(err, mcpconn.ErrUnreadable):
		return syncFailure, locale.Pick("The file of this machine's MCP services (mcp-connections.json) cannot be read, so nothing was sent or changed.",
			"Файл MCP-сервисов этой машины (mcp-connections.json) не читается, поэтому ничего не отправлено и не изменено.")
	}
	return hubSyncWords(err, "connections-shared / mcp-shared")
}

// mcpLeftMessage is why a service did not travel, or does not work where it came, and what would change that. here:
// one of this machine's.
func mcpLeftMessage(l mcpconn.Left, here bool) string {
	why := mcpLeftWhy(l, here)
	if l.Machine != "" {
		return locale.Pick("It is only on "+l.Machine+". ", "Он есть только на "+l.Machine+". ") + why
	}
	return why
}

func mcpLeftWhy(l mcpconn.Left, here bool) string {
	switch l.Reason {
	case mcpconn.StayPrivate:
		return locale.Pick("It was here before the machine became yours. Remove it and connect it again to have it on your machines.",
			"Он был здесь до того, как машина стала вашей. Удалите его и подключите заново, чтобы он появился на ваших машинах.")
	case mcpconn.StayAgent:
		return locale.Pick("It comes from the settings of an agent on its machine. Connect it in Settings → Connections to have it everywhere.",
			"Он взят из настроек агента на своей машине. Подключите его в разделе «Настройки → Подключения», чтобы он был везде.")
	case mcpconn.StayProgram:
		return locale.Pick("It is a program that is started on its own machine.", "Это программа, которая запускается на своей машине.")
	case mcpconn.StayAddress:
		return locale.Pick("Its address works only on its own machine.", "Его адрес работает только на своей машине.")
	case mcpconn.StayFile:
		return locale.Pick("One of its settings is a file of its machine.", "Одна из его настроек — файл на своей машине.")
	case mcpconn.StayClaude:
		return locale.Pick("It signs in with a Claude account, and those sign-ins never leave their machine.", "Он входит через аккаунт Claude, а такие входы не покидают свою машину.")
	case mcpconn.StaySignIn:
		return locale.Pick("Nobody is signed in to it. Sign in, and it goes to your other machines.", "В него не выполнен вход. Войдите, и он появится на других ваших машинах.")
	case mcpconn.StayClash:
		if here {
			return locale.Pick("Your other machines have a connection of their own to the same service. Remove one of the two.", "На других машинах есть своё подключение к этому же сервису. Удалите одно из двух.")
		}
		return locale.Pick("This machine has a connection of its own to the same service. Remove one of the two.", "На этой машине есть своё подключение к этому же сервису. Удалите одно из двух.")
	case mcpconn.StayTwo:
		return locale.Pick("Its sign-in or address here is another one than on your other machines. Each goes on with its own until you choose in Settings → Machines, «Safe of this machine».",
			"Вход в него или его адрес здесь не такие, как на других ваших машинах. Каждая пользуется своим, пока вы не выберете в разделе «Настройки → Машины», «Сейф этой машины».")
	case mcpconn.StayNamed:
		return locale.Pick("Its key is the secret "+l.Secret+" of the safe, and your other machines have another secret under this name, or none. Choose between the two in Settings → Machines, or put the secret again, and the service goes to them.",
			"Его ключ — секрет "+l.Secret+" из сейфа, а на других ваших машинах под этим именем другой секрет или его нет. Выберите одно из двух значений в разделе «Настройки → Машины» или положите секрет заново, и сервис появится на них.")
	case mcpconn.StayHeld:
		return locale.Pick("Its credentials cannot be read or do not fit the hub's safe. Connect it again.", "Его учётные данные не читаются или не помещаются в сейф хаба. Подключите его заново.")
	case mcpconn.StayNoSecret:
		return locale.Pick("Its credentials are not in the hub's safe. Sign in again.", "Его учётных данных нет в сейфе хаба. Войдите заново.")
	case mcpconn.StayNoProgram:
		return locale.Pick("It came, and does not work here: "+l.Program+" is not installed on this machine.", "Он приехал, но здесь не работает: на этой машине не установлен "+l.Program+".")
	case mcpconn.StayNewer:
		return locale.Pick("This version of harnessly does not know the service. Update this machine.", "Эта версия harnessly не знает такого сервиса. Обновите эту машину.")
	}
	return locale.Pick("It could not be moved.", "Не удалось перенести.")
}

// turnMCP switches the sync and, when it goes on, makes the first round at once.
func turnMCP(d deps, ms *mcpconn.Service, on bool) error {
	if err := mcpSwitch(d).set(on); err != nil {
		return err
	}
	if on {
		_ = ms.Sync()
	}
	return nil
}

func mcpSyncRoute(d deps, w http.ResponseWriter, r *http.Request) {
	ms := mcpFor(d)
	switch {
	case r.Method != http.MethodPut && r.Method != http.MethodPost:
		secretJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
		return
	case mcpSyncView(d, ms) == nil:
		noHubList(w)
		return
	case r.Method == http.MethodPost:
		_ = ms.Sync()
		ms.Soon() // what came is tried by the loop
	default:
		on, ok := readSwitch(w, r)
		if !ok {
			return
		}
		if err := turnMCP(d, ms, on); err != nil {
			refusePinned(w, err)
			return
		}
		agent.Log("info", "mcp: the sync was switched", agent.F{K: "on", V: on})
	}
	secretJSON(w, http.StatusOK, map[string]any{"sync": mcpSyncView(d, ms)})
}

// mcpSyncItem is the settings key sync.mcp.
func mcpSyncItem(d deps) settingsctl.Item {
	ms := mcpFor(d)
	return settingsctl.Item{Key: "sync.mcp", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindBool,
		Title: locale.Pick("MCP services on all my machines", "MCP-сервисы на всех моих машинах"),
		Description: locale.Pick("A service connected, changed or removed here (mail, calendars, an API or an MCP server of your own) does the same on your other machines, its sign-in included; the sign-ins lie in the hub's safe and one machine at a time renews them. Programs of this machine, servers of the agents' own settings and Claude accounts stay.",
			"Сервис, подключённый, изменённый или удалённый здесь (почта, календари, свой API или MCP-сервер), меняется и на других ваших машинах вместе со входом; входы лежат в сейфе хаба, продлевает их одна машина за раз. Программы этой машины, серверы из настроек агентов и аккаунты Claude остаются."),
		Shown: func() bool { return mcpSyncView(d, ms) != nil },
		State: func() []string {
			if v := mcpSyncView(d, ms); v != nil {
				return v.lines()
			}
			return nil
		},
		Get: func() (string, error) { return boolOnOff(ms.Following()), nil },
		Set: func(v string) error { return turnMCP(d, ms, strings.TrimSpace(v) == settingsctl.On) },
	}
}

// machineName is how the person's other machines are told of this one.
func machineName() string {
	host, _ := os.Hostname()
	return host
}
