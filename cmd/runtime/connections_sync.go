package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/connections"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// The connections of the person follow them (docs/connections.md «On every machine of the person»): connections.Service
// keeps this machine's list and the record in the hub's safe in step; here is the way to that safe, the switch, its
// words and its settings key, sync.connections.
//
//	PUT  <platform>/connections/sync {on}   the switch -> {sync}
//	POST <platform>/connections/sync        one round now -> {sync}

// connectionsSyncEnv pins the sync of this machine: on or off. Anything else leaves it to the person.
const connectionsSyncEnv = "RUNTIME_CONNECTIONS_SYNC"

func connSwitch(d deps) followSwitch {
	return followSwitch{dataDir: d.DataDir, file: "connections-sync", env: connectionsSyncEnv}
}

// connRecord is the person's record of their connections in the hub's safe (sys/connections of their folder), and the
// way of the credentials between this machine's file and that folder.
type connRecord struct {
	remote *secrets.Remote
	safe   *secrets.Safe
	uses   *connSecrets
}

var _ connections.Keeper = connRecord{}

// connHubError keeps what the hub or the agent said, under the word the connections know a refusal by.
func connHubError(err error) error {
	if secrets.ReasonOf(err) == secrets.ReasonDenied {
		return fmt.Errorf("%w: the hub keeps no list of connections for this machine: %w", connections.ErrDenied, err)
	}
	return err
}

func (c connRecord) ReadIndex(person string) (string, error) {
	v, err := c.remote.ReadSys(person, secrets.SysConnections)
	if err != nil && secrets.ReasonOf(err) == secrets.ReasonNotFound {
		return "", nil
	}
	return v, connHubError(err)
}

func (c connRecord) WriteIndex(person, v string) error {
	return connHubError(c.remote.WriteSys(person, secrets.SysConnections, v))
}

func (c connRecord) Who() (connections.Owner, error) {
	o, err := c.remote.Who()
	if errors.Is(err, secrets.ErrWhoUnknown) {
		return connections.Owner{}, connections.ErrOlderHub
	}
	out := connections.Owner{Person: o.Person, Handed: o.Handed}
	if o.Since > 0 {
		out.Since = time.UnixMilli(o.Since)
	}
	return out, connHubError(err)
}

func (c connRecord) Kept() (map[string]bool, error) {
	names, err := c.remote.Names()
	return names, connHubError(err)
}

func (c connRecord) InFile(name string) bool { return c.safe.Local.Has(name) }

// Raise moves the credentials of one connection into the hub's safe. A sign-in of a Claude subscription among them is
// refused: it never leaves its machine.
func (c connRecord) Raise(person, name string) error {
	err := c.safe.Raise(person, name, name, "", func(value string) error {
		var cred connections.Credentials
		_ = json.Unmarshal([]byte(value), &cred)
		for _, v := range cred {
			if agents.ClaudeSubscriptionToken(v) {
				return connections.ErrSignIn
			}
		}
		return nil
	})
	switch {
	case err == nil:
		// The safe has it: the file's copy would only stand in its shadow.
		_ = c.safe.Local.Remove(name)
		return nil
	case errors.Is(err, connections.ErrSignIn):
		return err
	case secrets.ReasonOf(err) == secrets.ReasonExists:
		return connections.ErrTaken
	case secrets.OfOne(err):
		return fmt.Errorf("%w: %w", connections.ErrHeld, err)
	}
	return connHubError(err)
}

func (c connRecord) Forget(name string) error {
	c.uses.forget(name)
	if err := c.remote.Remove(name); err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
		return connHubError(err)
	}
	return nil
}

func (c connRecord) DropFile(name string) error {
	c.uses.forget(name)
	if err := c.safe.Local.Remove(name); err != nil && secrets.ReasonOf(err) != secrets.ReasonNotFound {
		return err
	}
	return nil
}

// connSyncView is the sync as the page and the CLI are told it; nil on a machine whose safe is not the hub's.
func connSyncView(d deps, cs *connections.Service) *syncView {
	if safeFor(d).where.Mode != safeModeHub {
		return nil
	}
	st, sw := cs.SyncState(), connSwitch(d)
	out := &syncView{On: cs.Following(), Here: []syncLeft{}, Waiting: []syncLeft{}}
	if !st.At.IsZero() {
		out.At = st.At.UnixMilli()
	}
	_, out.Pinned = sw.pinned()
	for _, l := range st.Here {
		out.Here = append(out.Here, syncLeft{l.ID, l.Name, l.Reason, connLeftMessage(l.Reason, true)})
	}
	for _, l := range st.Waiting {
		out.Waiting = append(out.Waiting, syncLeft{l.ID, l.Name, l.Reason, connLeftMessage(l.Reason, false)})
	}
	switch {
	case !out.On && out.Pinned:
		out.State, out.Message = syncOff, pinnedWords(connectionsSyncEnv)
	case !out.On:
		out.State, out.Message = syncOff, locale.Pick("Off: the connections of this machine and of your others change apart.", "Выключена: подключения этой машины и остальных меняются отдельно.")
	case st.Err != nil:
		out.State, out.Message = connSyncWords(st.Err)
	case st.At.IsZero():
		out.State, out.Message = syncStarting, locale.Pick("The first sync is on its way.", "Идёт первая синхронизация.")
	default:
		out.State, out.Message = syncOK, locale.Pick("On: your connections are the same on all your machines.", "Включена: ваши подключения одинаковы на всех ваших машинах.")
	}
	return out
}

func connSyncWords(err error) (state, message string) {
	switch {
	case errors.Is(err, connections.ErrOlderHub):
		return syncOlder, locale.Pick("The hub or the machine agent is of an earlier version and cannot say whose machine this is. Until it is updated, the connections of this machine stay on it.",
			"Хаб или агент машины старой версии и не может сказать, чья это машина. До обновления подключения этой машины остаются на ней.")
	case errors.Is(err, connections.ErrRecordNewer):
		return syncFailure, locale.Pick("The list in the hub was written by a later version of harnessly. Update this machine.", "Список в хабе записан более новой версией harnessly. Обновите эту машину.")
	case errors.Is(err, connections.ErrRecord), errors.Is(err, connections.ErrSharedAccountConflict):
		return syncFailure, locale.Pick("The list in the hub cannot be read, so nothing was changed.", "Список в хабе не читается, поэтому ничего не изменено.")
	case errors.Is(err, connections.ErrUnreadable):
		return syncFailure, locale.Pick("The file of this machine's connections (connections.json) cannot be read, so nothing was sent or changed.",
			"Файл подключений этой машины (connections.json) не читается, поэтому ничего не отправлено и не изменено.")
	}
	return hubSyncWords(err, "connections-shared")
}

// connLeftMessage is why a connection did not travel and what would let it: here, one of this machine's.
func connLeftMessage(reason string, here bool) string {
	switch reason {
	case connections.StayPrivate:
		return locale.Pick("It was here before the machine became yours. Connect it again to have it on your machines.",
			"Оно было здесь до того, как машина стала вашей. Подключите его заново, чтобы оно появилось на ваших машинах.")
	case connections.StayClash:
		if here {
			return locale.Pick("Your other machines have another connection to the same address with the same login, and nothing proves it is one account. Remove one of the two.",
				"На других машинах есть другое подключение к тому же адресу с тем же логином, и нет доказательств, что это один аккаунт. Удалите одно из двух.")
		}
		return locale.Pick("This machine has another connection to the same address with the same login, and nothing proves it is one account. Remove one of the two.",
			"На этой машине есть другое подключение к тому же адресу с тем же логином, и нет доказательств, что это один аккаунт. Удалите одно из двух.")
	case connections.StayNoSecret:
		return locale.Pick("Its credentials are not in the hub's safe. Connect it again.", "Его учётных данных нет в сейфе хаба. Подключите его заново.")
	case connections.StayHeld:
		return locale.Pick("Its credentials cannot be read on this machine or do not fit the hub's safe. Connect it again.",
			"Его учётные данные не читаются на этой машине или не помещаются в сейф хаба. Подключите его заново.")
	case connections.StaySignIn:
		return locale.Pick("Its token is the sign-in of a Claude subscription, which never leaves its machine.", "Его токен — вход по подписке Claude, он не покидает свою машину.")
	}
	return locale.Pick("It could not be moved.", "Не удалось перенести.")
}

// turnConnections switches the sync and, when it goes on, makes the first round at once.
func turnConnections(d deps, cs *connections.Service, on bool) error {
	if err := connSwitch(d).set(on); err != nil {
		return err
	}
	if on {
		_ = cs.Sync()
	}
	return nil
}

func connSyncRoute(d deps, cs *connections.Service, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		connJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "Method not allowed"})
		return
	}
	if connSyncView(d, cs) == nil {
		noHubList(w)
		return
	}
	if r.Method == http.MethodPut {
		on, ok := readSwitch(w, r)
		if !ok {
			return
		}
		if err := turnConnections(d, cs, on); err != nil {
			refusePinned(w, err)
			return
		}
		agent.Log("info", "connections: the sync was switched", agent.F{K: "on", V: on})
	} else {
		_ = cs.Sync()
	}
	connJSON(w, http.StatusOK, map[string]any{"sync": connSyncView(d, cs)})
}

// connectionsSyncItem is the settings key sync.connections.
func connectionsSyncItem(d deps) settingsctl.Item {
	cs := connectionsFor(d)
	return settingsctl.Item{Key: "sync.connections", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindBool,
		Title: locale.Pick("Connections on all my machines", "Подключения на всех моих машинах"),
		Description: locale.Pick("A tracker, wiki or code host connected, changed or removed here does the same on your other machines; the credentials lie in the hub's safe. MCP servers and their sign-ins stay on their machine.",
			"Трекер, вики или хостинг кода, подключённый, изменённый или удалённый здесь, меняется и на других ваших машинах; учётные данные лежат в сейфе хаба. MCP-серверы и входы в них остаются на своей машине."),
		Shown: func() bool { return connSyncView(d, cs) != nil },
		State: func() []string {
			if v := connSyncView(d, cs); v != nil {
				return v.lines()
			}
			return nil
		},
		Get: func() (string, error) { return boolOnOff(cs.Following()), nil },
		Set: func(v string) error { return turnConnections(d, cs, strings.TrimSpace(v) == settingsctl.On) },
	}
}
