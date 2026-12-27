package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// What follows the person to all their machines — the API accounts (profile_providers.go), the connections
// (connections_sync.go) and the memory of the projects (memory_follow.go) — has one kind of switch and is told of in one
// shape, on the pages, in the settings and in the CLI.

// followSwitch is the switch of one of them. It is on unless somebody said otherwise: the operator of the machine by
// the variable env, which has the last word, or the person, whose word lies in the file of the data folder.
type followSwitch struct {
	dataDir, file, env string
	// locked says the installation keeps it on for everybody (docs/hub/installation.md); nil never does.
	locked func() bool
}

func (s followSwitch) path() string { return filepath.Join(s.dataDir, "v2", s.file) }

// pinned is what the operator of the machine chose for it; ok is false when they left it to the person.
func (s followSwitch) pinned() (on, ok bool) {
	if s.locked != nil && s.locked() {
		return true, true
	}
	if s.env == "" {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(s.env))) {
	case "on", "1", "true":
		return true, true
	case "off", "0", "false":
		return false, true
	}
	return false, false
}

// on says whether it follows. A file that is there and cannot be read is no yes.
func (s followSwitch) on() bool {
	if on, ok := s.pinned(); ok {
		return on
	}
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && strings.TrimSpace(string(raw)) == "on"
}

func (s followSwitch) set(on bool) error {
	if now, ok := s.pinned(); ok {
		if now == on {
			return nil
		}
		if s.env == "" {
			return &settingsctl.Said{Message: locale.Pick("The installation keeps this sync on for everybody.", "Эту синхронизацию для всех включает установка, её нельзя выключить.")}
		}
		return &settingsctl.Said{Message: locale.Pick("This sync is set for this machine by "+s.env+".", "Эту синхронизацию на этой машине задаёт "+s.env+".")}
	}
	return appstore.WriteFileAtomic(s.path(), []byte(boolOnOff(on)+"\n"))
}

// syncLog writes what a sync did into the runtime's log.
func syncLog(level, msg string, kv ...string) {
	fields := make([]agent.F, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		fields = append(fields, agent.F{K: kv[i], V: kv[i+1]})
	}
	agent.Log(level, msg, fields...)
}

// Kinds of the state, as the page draws them.
const (
	syncOff      = "off"
	syncStarting = "starting"
	syncOK       = "ok"
	syncOlder    = "older-hub"
	syncRefusal  = "refused"
	syncAway     = "away"
	syncFailure  = "failed"
	// syncIdle: on, and there is something on this machine it cannot be done for.
	syncIdle = "idle"
)

// syncLeft is one thing that did not travel, and why.
type syncLeft struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// syncView is one sync as the page and the CLI are told it.
type syncView struct {
	On     bool `json:"on"`
	Pinned bool `json:"pinned"`
	// State is one of the kinds above, Message its words.
	State   string `json:"state"`
	Message string `json:"message"`
	// At is the last sync that went through (ms).
	At int64 `json:"at,omitempty"`
	// Here stays on this machine, Waiting did not come to it.
	Here    []syncLeft `json:"here"`
	Waiting []syncLeft `json:"waiting"`
}

// lines are the state for a person and an agent in a terminal: what it is, when, and what did not travel with the reason.
func (v syncView) lines() []string {
	out := []string{v.Message}
	if v.At != 0 {
		out = append(out, locale.Pick("Last sync: ", "Последняя синхронизация: ")+time.UnixMilli(v.At).Format(time.RFC3339))
	}
	for _, l := range v.Here {
		out = append(out, locale.Pick("Stays here: ", "Остаётся здесь: ")+l.Name+". "+l.Message)
	}
	for _, l := range v.Waiting {
		out = append(out, locale.Pick("Waits: ", "Ждёт: ")+l.Name+". "+l.Message)
	}
	return out
}

// pinnedWords are the words of a sync the operator of the machine switched off.
func pinnedWords(env string) string {
	return locale.Pick("Off: "+env+" is set on this machine.", "Выключена: на этой машине задано "+env+".")
}

// hubSyncWords is what a round the hub's safe did not serve means and what to do; switches names the hub's switches that
// stand before the list. Where the hub or the agent said something of its own, it is passed on.
func hubSyncWords(err error, switches string) (state, message string) {
	switch agent.SafeCode(err) {
	case agent.SafeKillSwitch:
		return syncRefusal, locale.Pick("The machine agent is switched off here (the kill switch), so no list of yours is read or written.",
			"Агент машины здесь выключен (аварийный выключатель), поэтому ваши списки не читаются и не пишутся.")
	case agent.SafePolicy:
		return syncRefusal, locale.Pick("The policy of this machine (policy.toml, keys) does not allow it.", "Политика этой машины (policy.toml, keys) этого не разрешает.")
	case agent.SafeRelink:
		return syncRefusal, locale.Pick("This machine came to you from somebody else. Accept it in the hub, on the page of your machines.",
			"Эта машина досталась вам от другого человека. Примите её в хабе, на странице ваших машин.")
	case agent.SafeOwnerOff:
		return syncRefusal, locale.Pick("The hub has switched off the account of this machine's owner.", "Хаб отключил аккаунт владельца этой машины.")
	case agent.SafeRecordOff:
		return syncRefusal, locale.Pick("The hub does not keep this list for you: its switch "+switches+" is off.",
			"Хаб не хранит этот список для вас: выключен "+switches+".")
	case agent.SafeNotEnabled:
		return syncAway, locale.Pick("The hub keeps no safe for this machine (secrets on the hub are off).", "Хаб не держит сейф для этой машины (секреты на хабе выключены).")
	}
	switch secrets.ReasonOf(err) {
	case secrets.ReasonDenied:
		return syncRefusal, locale.Pick("The hub does not give this machine your list.", "Хаб не отдаёт этой машине ваш список.")
	case secrets.ReasonUnavailable:
		return syncAway, locale.Pick("The hub does not answer. The sync goes on by itself once it does.", "Хаб не отвечает. Синхронизация продолжится сама, когда он ответит.")
	}
	return syncFailure, locale.Pick("The last sync did not go through. It is tried again by itself.", "Последняя синхронизация не прошла. Она повторится сама.")
}

// The refusals the switches' routes share.

func noHubList(w http.ResponseWriter) {
	secretJSON(w, http.StatusConflict, map[string]string{"error": "no-hub", "message": locale.Pick("This machine keeps its secrets itself: there is no list of yours in a hub.", "Эта машина хранит секреты сама: вашего списка в хабе нет.")})
}

func refusePinned(w http.ResponseWriter, err error) {
	message := locale.Pick("It did not work. Try again.", "Не получилось. Попробуйте ещё раз.")
	var said *settingsctl.Said
	if errors.As(err, &said) {
		message = said.Message
	}
	secretJSON(w, http.StatusConflict, map[string]string{"error": "pinned", "message": message})
}

// readSwitch reads {on: bool}; ok is false when it answered the request itself.
func readSwitch(w http.ResponseWriter, r *http.Request) (on, ok bool) {
	var in struct {
		On *bool `json:"on"`
	}
	if !readSecretBody(r, &in) || in.On == nil {
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request", "message": locale.Pick("It did not work. Try again.", "Не получилось. Попробуйте ещё раз.")})
		return false, false
	}
	return *in.On, true
}
