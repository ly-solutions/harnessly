package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/extproviders"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/secrets"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
)

// The API accounts of the person follow them: extproviders.Shared keeps this machine's registry and the list in the
// hub's safe in step, and here is its switch, its words and its settings key, sync.providers (docs/hub/store.md).

// providersSyncEnv pins the sync of this machine: on or off. Anything else leaves it to the person.
const providersSyncEnv = "RUNTIME_PROVIDERS_SYNC"

// accountSync is the sync of a data folder.
type accountSync struct {
	shared  *extproviders.Shared
	dataDir string
	mode    string // the safe's mode
}

var (
	accountSyncsMu sync.Mutex
	accountSyncs   = map[string]*accountSync{}
)

// accountSyncFor is the process's one sync of a data folder; its registry (extProvidersFor) tells it of the edits.
func accountSyncFor(d deps) *accountSync {
	svc := extProvidersFor(d)
	accountSyncsMu.Lock()
	defer accountSyncsMu.Unlock()
	if a := accountSyncs[d.DataDir]; a != nil {
		return a
	}
	sf := safeFor(d)
	a := &accountSync{dataDir: d.DataDir, mode: sf.where.Mode}
	a.shared = &extproviders.Shared{Svc: svc, Safe: sf.store, On: a.on,
		Ask: func(name, site string) {
			providerSecretAsk(sf)(name, site, locale.Pick("An API account of yours from another machine uses this key on this server.",
				"Этот ключ на этом сервере использует ваш API-аккаунт с другой машины."))
		},
		Log: func(level, msg string, kv ...string) {
			fields := make([]agent.F, 0, len(kv)/2)
			for i := 0; i+1 < len(kv); i += 2 {
				fields = append(fields, agent.F{K: kv[i], V: kv[i+1]})
			}
			agent.Log(level, msg, fields...)
		}}
	accountSyncs[d.DataDir] = a
	return a
}

// hub: the safe of this machine is the hub's, so there is a list to follow.
func (a *accountSync) hub() bool { return a.mode == safeModeHub }

func (a *accountSync) file() string { return filepath.Join(a.dataDir, "v2", "providers-sync") }

// pinned is what the operator of the machine chose for it; ok is false when they left it to the person.
func (a *accountSync) pinned() (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(providersSyncEnv))) {
	case "on", "1", "true":
		return true, true
	case "off", "0", "false":
		return false, true
	}
	return false, false
}

// on: the accounts follow the person unless somebody said otherwise. A file that is there and cannot be read is no yes.
func (a *accountSync) on() bool {
	if !a.hub() {
		return false
	}
	if on, ok := a.pinned(); ok {
		return on
	}
	raw, err := os.ReadFile(a.file())
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	return err == nil && strings.TrimSpace(string(raw)) == "on"
}

func (a *accountSync) set(on bool) error {
	if now, ok := a.pinned(); ok {
		if now == on {
			return nil
		}
		return &settingsctl.Said{Message: locale.Pick("The sync of the accounts is set for this machine by "+providersSyncEnv+".",
			"Синхронизацию аккаунтов на этой машине задаёт "+providersSyncEnv+".")}
	}
	value := "off\n"
	if on {
		value = "on\n"
	}
	return appstore.WriteFileAtomic(a.file(), []byte(value))
}

// accountSyncTimeout bounds a round somebody waits for.
const accountSyncTimeout = 45 * time.Second

// turn switches the sync and, when it goes on, makes the first round at once. That the hub does not answer is no
// failure of the switch: the state says it.
func (a *accountSync) turn(ctx context.Context, on bool) error {
	if err := a.set(on); err != nil {
		return err
	}
	if on {
		ctx, cancel := context.WithTimeout(ctx, accountSyncTimeout)
		defer cancel()
		_ = a.shared.Sync(ctx)
	}
	return nil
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
)

type accountLeft struct {
	extproviders.Left
	Message string `json:"message"`
}

// accountSyncView is the sync as the page and the CLI are told it.
type accountSyncView struct {
	On     bool `json:"on"`
	Pinned bool `json:"pinned"`
	// State is one of the kinds above, Message its words.
	State   string        `json:"state"`
	Message string        `json:"message"`
	At      int64         `json:"at,omitempty"`
	Here    []accountLeft `json:"here"`
	Waiting []accountLeft `json:"waiting"`
}

func (a *accountSync) view() accountSyncView {
	st := a.shared.State()
	out := accountSyncView{On: a.on(), At: st.At, Here: []accountLeft{}, Waiting: []accountLeft{}}
	_, out.Pinned = a.pinned()
	for _, l := range st.Here {
		out.Here = append(out.Here, accountLeft{l, accountLeftMessage(l.Reason)})
	}
	for _, l := range st.Waiting {
		out.Waiting = append(out.Waiting, accountLeft{l, accountLeftMessage(l.Reason)})
	}
	switch {
	case !out.On && out.Pinned:
		out.State, out.Message = syncOff, locale.Pick("Off: "+providersSyncEnv+" is set on this machine.", "Выключена: на этой машине задано "+providersSyncEnv+".")
	case !out.On:
		out.State, out.Message = syncOff, locale.Pick("Off: the accounts of this machine and of your others change apart.", "Выключена: аккаунты этой машины и остальных меняются отдельно.")
	case st.Err != nil:
		out.State, out.Message = accountSyncWords(st.Err)
	case st.At == 0:
		out.State, out.Message = syncStarting, locale.Pick("The first sync is on its way.", "Идёт первая синхронизация.")
	default:
		out.State, out.Message = syncOK, locale.Pick("On: your API accounts are the same on all your machines.", "Включена: ваши API-аккаунты одинаковы на всех ваших машинах.")
	}
	return out
}

// accountSyncWords is what a failed round means and what to do. Where the hub or the agent said something of its own,
// it is passed on.
func accountSyncWords(err error) (state, message string) {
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
		return syncRefusal, locale.Pick("The hub does not keep this list for you: its switch providers-shared or connections-shared is off.",
			"Хаб не хранит этот список для вас: выключен providers-shared или connections-shared.")
	case agent.SafeNotEnabled:
		return syncAway, locale.Pick("The hub keeps no safe for this machine (secrets on the hub are off).", "Хаб не держит сейф для этой машины (секреты на хабе выключены).")
	}
	switch {
	case errors.Is(err, secrets.ErrWhoUnknown):
		return syncOlder, locale.Pick("The hub or the machine agent is of an earlier version and cannot say whose machine this is. Until it is updated, move the accounts by hand: publish there, import here.",
			"Хаб или агент машины старой версии и не может сказать, чья это машина. До обновления переносите аккаунты вручную: publish на той машине, import на этой.")
	case errors.Is(err, extproviders.ErrListNewer):
		return syncFailure, locale.Pick("The list in the hub was written by a later version of harnessly. Update this machine.", "Список в хабе записан более новой версией harnessly. Обновите эту машину.")
	case errors.Is(err, extproviders.ErrListBad):
		return syncFailure, locale.Pick("The list in the hub cannot be read, so nothing was changed.", "Список в хабе не читается, поэтому ничего не изменено.")
	case errors.Is(err, extproviders.ErrListBig):
		return syncFailure, locale.Pick("The list does not fit the hub's safe. Remove models or variables you do not use.", "Список не помещается в сейф хаба. Уберите ненужные модели или переменные.")
	case errors.Is(err, extproviders.ErrUnreadable):
		return syncFailure, locale.Pick("The file of this machine's accounts (providers.json) cannot be read, so nothing was sent or changed.",
			"Файл аккаунтов этой машины (providers.json) не читается, поэтому ничего не отправлено и не изменено.")
	}
	switch secrets.ReasonOf(err) {
	case secrets.ReasonDenied:
		return syncRefusal, locale.Pick("The hub does not give this machine your list.", "Хаб не отдаёт этой машине ваш список.")
	case secrets.ReasonUnavailable:
		return syncAway, locale.Pick("The hub does not answer. The sync goes on by itself once it does.", "Хаб не отвечает. Синхронизация продолжится сама, когда он ответит.")
	}
	return syncFailure, locale.Pick("The last sync did not go through. It is tried again by itself.", "Последняя синхронизация не прошла. Она повторится сама.")
}

// accountLeftMessage is why an account did not travel, and what would let it.
func accountLeftMessage(reason string) string {
	switch reason {
	case extproviders.StayLocal:
		return locale.Pick("Its server is on this machine or its network, or has no https.", "Его сервер на этой машине или в её сети, либо без https.")
	case extproviders.StayProxy:
		return locale.Pick("It has a proxy of its own, which other machines may not reach.", "У него свой прокси, с других машин он может быть недоступен.")
	case extproviders.StayVariable:
		return locale.Pick("A variable of its launch sends requests elsewhere or may hold a secret.", "Переменная запуска уводит запросы на другой адрес или может содержать секрет.")
	case extproviders.StayPath:
		return locale.Pick("A variable of its launch names a file of this machine.", "Переменная запуска указывает на файл этой машины.")
	case extproviders.StayVault:
		return locale.Pick("Its secret is a vault: reference.", "Его секрет задан ссылкой vault:.")
	case extproviders.StayKeyHere:
		return locale.Pick("The secret it names is in this machine's file only. Move it to the hub's safe.", "Названный в нём секрет лежит только в файле этой машины. Перенесите его в сейф хаба.")
	case extproviders.StayPrivate:
		return locale.Pick("It was here before the machine became yours.", "Он был здесь до того, как машина стала вашей.")
	case extproviders.StayCopy:
		return locale.Pick("It is a copy from a machine that has not put its accounts into the list yet.", "Это копия с машины, которая ещё не положила свои аккаунты в список.")
	case extproviders.ReasonSubscriptionToken:
		return locale.Pick("Its key is the sign-in of a Claude subscription, which never leaves its machine.", "Его ключ — вход по подписке Claude, он не покидает свою машину.")
	case extproviders.ReasonSecretUnbound:
		return locale.Pick("Its key is not allowed for its server yet.", "Его ключ ещё не разрешён для его сервера.")
	case extproviders.ReasonNoSecret:
		return locale.Pick("Its key is not in the hub's safe.", "Его ключа нет в сейфе хаба.")
	case extproviders.ReasonTooMany:
		return locale.Pick("There are too many accounts here already. Remove one you do not use.", "Здесь уже слишком много аккаунтов. Удалите ненужный.")
	case extproviders.WaitBad:
		return locale.Pick("This version of harnessly does not understand its entry in the list.", "Эта версия harnessly не понимает его запись в списке.")
	}
	return locale.Pick("It could not be moved.", "Не удалось перенести.")
}

// lines are the state for a person and an agent in a terminal: what it is, when, and what did not travel with the reason.
func (v accountSyncView) lines() []string {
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

// providerTransferItem is the settings key sync.providers: on and off are the switch, publish and import one round by hand.
func providerTransferItem(d deps) settingsctl.Item {
	a := accountSyncFor(d)
	return settingsctl.Item{Key: "sync.providers", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindEnum,
		Title: locale.Pick("API accounts on all my machines", "API-аккаунты на всех моих машинах"),
		Description: locale.Pick("An API account added, changed or removed here does the same on your other machines; the keys lie in the hub's safe. Claude sign-ins, local servers and accounts with a proxy stay. publish puts this machine's accounts into the list now, import takes the list now.",
			"API-аккаунт, добавленный, изменённый или удалённый здесь, меняется и на других ваших машинах; ключи лежат в сейфе хаба. Входы Claude, локальные серверы и аккаунты с прокси остаются на месте. publish сейчас кладёт аккаунты этой машины в список, import сейчас забирает список."),
		Shown: a.hub,
		Options: func() []settingsctl.Option {
			return []settingsctl.Option{
				{Value: "on", Label: locale.Pick("On", "Включена")},
				{Value: "off", Label: locale.Pick("Off", "Выключена")},
				{Value: "publish", Label: locale.Pick("Put my accounts into the list now", "Положить мои аккаунты в список сейчас")},
				{Value: "import", Label: locale.Pick("Take the accounts of the list now", "Забрать аккаунты из списка сейчас")},
			}
		},
		State: func() []string { return a.view().lines() },
		Get: func() (string, error) {
			if a.on() {
				return "on", nil
			}
			return "off", nil
		},
		Set: func(v string) error {
			if !a.hub() {
				return &settingsctl.Said{Message: locale.Pick("Hub safe required", "Нужен сейф хаба")}
			}
			ctx, cancel := context.WithTimeout(context.Background(), accountSyncTimeout)
			defer cancel()
			var err error
			switch v {
			case "on", "off":
				return a.turn(ctx, v == "on")
			case "publish":
				err = a.shared.Publish(ctx)
			default:
				err = a.shared.Take(ctx)
			}
			if err != nil {
				_, message := accountSyncWords(err)
				return &settingsctl.Said{Message: message}
			}
			return nil
		}}
}
