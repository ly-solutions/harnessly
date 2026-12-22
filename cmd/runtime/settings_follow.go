package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/bgmodel"
	"github.com/ly-solutions/harnessly/internal/design"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/settingsctl"
	"github.com/ly-solutions/harnessly/internal/settingsync"
	"github.com/ly-solutions/harnessly/internal/telemetry"
	"github.com/ly-solutions/harnessly/internal/wire"
)

// The settings of harnessly go with the person to all their machines (internal/settingsync, docs/hub/settings-sync.md).
// This file says which of them do, takes the changes made here to the package, and its words to the page and the CLI.

// keyConfirmConnectors is a runtime setting no catalog shows: it goes with the person all the same.
const keyConfirmConnectors = "runtime.confirmConnectorActions"

const backgroundPrefix = "background."

// followOf is how a setting goes with the person, and staysOf why another one does not: each setting of the catalog is
// in one of the two (TestEverySettingFollowsOrSaysWhyNot).
func followOf(key string, d deps) *settingsctl.Follow {
	def := runtimeSettingValues(wire.DefaultRuntimeSettings())
	loose := func(value string) func(string) bool { return func(v string) bool { return v == value } }
	switch key {
	case "runtime.idleStop", "runtime.limitContinue", "runtime.restartContinue", "runtime.autoTitles", "runtime.nextPrompt",
		"runtime.delegation.maxChildren", "runtime.delegation.delivery":
		return &settingsctl.Follow{Default: def[key]}
	case "runtime.delegation.anyChat":
		return &settingsctl.Follow{Default: def[key], Widens: loose(settingsctl.On)}
	case "runtime.delegation.answers":
		return &settingsctl.Follow{Default: def[key], Widens: loose(string(wire.AnswersParent))}
	case subagentDefaultKey:
		s := subagentDefaultFor(d.DataDir)
		return &settingsctl.Follow{Default: subagentDefaultOff, Fits: func(v string) error {
			if v != subagentDefaultOff && s.check.Load() == nil {
				// The chats are not up yet, so nobody knows which models are here.
				return settingsync.ErrNotYet
			}
			return s.refused(v)
		}}
	case "telemetry":
		// Switched off, the reports are not switched on again on every machine without the owner's own word.
		return &settingsctl.Follow{Default: settingsctl.On, Widens: loose(settingsctl.On),
			Fits: func(string) error {
				if productConsent == nil {
					return settingsync.ErrNotYet
				}
				return nil
			},
			Pinned: func() string {
				if off, by := telemetry.EnvOff(os.Getenv); off {
					return locale.Pick("Set for this machine by "+by+".", "На этой машине задаёт "+by+".")
				}
				return ""
			}}
	}
	if feature, ok := strings.CutPrefix(key, backgroundPrefix); ok {
		return backgroundFollow(feature, d)
	}
	return nil
}

func staysOf(key string) string {
	switch key {
	case "sync.profile", "sync.providers", "sync.connections", "sync.memory", "sync.settings", "sync.mcp":
		return locale.Pick("This machine: it says whether this very machine takes part.", "Эта машина: настройка говорит, участвует ли именно она.")
	case "safe.place":
		return locale.Pick("This machine: it says where this very machine keeps its safe.", "Эта машина: настройка говорит, где хранит сейф именно она.")
	case "providers":
		return locale.Pick("Your list of accounts, which follows you by its own sync (sync.providers).", "Ваш список аккаунтов: он ходит за вами своей синхронизацией (sync.providers).")
	case "environment.providers":
		return locale.Pick("The team's environment in the hub.", "Окружение команды в хабе.")
	}
	return ""
}

// agentHere says whether the CLI of an agent is on this machine; a test stands in for it.
var agentHere = func(name string) bool { _, err := exec.LookPath(name); return err == nil }

// backgroundFollow is the model of a background task: «<provider>/<model>», with the effort of the reasoning after a
// space, which the catalog's value has no place for.
func backgroundFollow(feature string, d deps) *settingsctl.Follow {
	runner := bgRunnerFor(d)
	if feature == bgmodel.FeatureNotifySummary {
		return &settingsctl.Follow{Default: backgroundAsNow, Fits: backgroundFits(feature, d)}
	}
	return &settingsctl.Follow{Default: backgroundAsNow, Fits: backgroundFits(feature, d),
		Get: func() (string, error) {
			c, ok := runner.Store.Get(feature)
			switch {
			case !ok:
				return backgroundAsNow, nil
			case c.Effort != "":
				return c.String() + " " + c.Effort, nil
			}
			return c.String(), nil
		},
		Take: func(v string) error {
			if v == backgroundAsNow {
				_, err := runner.Pick(feature, nil)
				return err
			}
			name, effort, _ := strings.Cut(v, " ")
			c, ok := bgmodel.ParseChoice(name)
			if !ok {
				return bgmodel.ErrBadModel
			}
			c.Effort = effort
			_, err := runner.Pick(feature, &c)
			return err
		}}
}

// backgroundFits says why this machine cannot run a feature on a model: its account or its agent is not here.
func backgroundFits(feature string, d deps) func(string) error {
	providers := extProvidersFor(d)
	return func(v string) error {
		if feature == bgmodel.FeatureInboxTriage && !inboxTriageEnabled(d.DataDir) {
			return settingsync.ErrNotYet
		}
		name, _, _ := strings.Cut(v, " ")
		c, ok := bgmodel.ParseChoice(name)
		if !ok || c.Provider == bgmodel.InboxGPTProfile {
			return nil
		}
		if _, err := providers.Get(c.Provider); err == nil {
			return nil
		}
		switch {
		case !bgmodel.IsAgent(c.Provider):
			return errors.New(locale.Pick("the account "+c.Provider+" is not on this machine", "на этой машине нет аккаунта "+c.Provider))
		case !agentHere(c.Provider):
			return errors.New(locale.Pick("the agent "+c.Provider+" is not on this machine", "на этой машине нет агента "+c.Provider))
		}
		return nil
	}
}

// settingsFollow is the sync of the settings of a data folder.
type settingsFollow struct {
	followSwitch
	sync *settingsync.Sync
	ctl  *settingsctl.Service
}

var (
	settingsFollowMu  sync.Mutex
	settingsFollowAll = map[string]*settingsFollow{}
)

// settingsFollowOf is the sync of a data folder when the catalog was made; nil before that.
func settingsFollowOf(dataDir string) *settingsFollow {
	settingsFollowMu.Lock()
	defer settingsFollowMu.Unlock()
	return settingsFollowAll[dataDir]
}

func settingsFollowFor(d deps) *settingsFollow {
	settingsCtlFor(d)
	return settingsFollowOf(d.DataDir)
}

// hubSettings is the person's settings in the hub, through the machine agent.
type hubSettings struct{ local agent.LocalSettings }

func (h hubSettings) Sync(ctx context.Context, in hubproto.SettingsSync) (hubproto.SettingsKept, error) {
	out, err := h.local.Sync(ctx, in)
	if agent.SafeCode(err) == hubproto.CodePersonChanged {
		return out, settingsync.ErrPersonChanged
	}
	return out, err
}

// newSettingsFollow makes the sync of a catalog that is not in use yet and ties the two together.
func newSettingsFollow(d deps, ctl *settingsctl.Service, link settingsync.Link) *settingsFollow {
	f := &settingsFollow{ctl: ctl, followSwitch: settingsSwitch(d.DataDir)}
	rs := runtimeSettingsFor(d.DataDir)
	items := []settingsync.Item{{Key: keyConfirmConnectors,
		Get: func() (string, error) { return string(rs.RuntimeSettings().ConfirmConnectorActions), nil },
		Take: func(v string) error {
			_, err := rs.Edit(func(s *wire.RuntimeSettings) { s.ConfirmConnectorActions = wire.OnOff(v) })
			return err
		},
		Fits:   func(v string) error { return unknownValue(v == "" || slices.Contains(wire.OnOffs, wire.OnOff(v))) },
		Widens: func(v string) bool { return wire.OnOff(v) == wire.Off }}}
	for _, it := range ctl.Items {
		if it.Follow != nil {
			items = append(items, followItem(it))
		}
	}
	f.sync = settingsync.New(settingsync.Config{
		Path: filepath.Join(d.DataDir, "v2", "settings-sync.json"), Items: items, Link: link, On: f.on,
		ChosenAt: func(key string) int64 {
			for _, c := range ctl.Journal.List(0, key) {
				if c.Via != settingsctl.ViaSync {
					return c.At
				}
			}
			return 0
		},
		Applied: func(key, old, value, machine string) {
			agent.Log("info", "settings: a change of another machine", agent.F{K: "setting", V: key}, agent.F{K: "machine", V: machine})
			ctl.Arrived(key, old, value, machine)
		},
		Refuse: refuseSignIn,
		Log:    func(msg string, kv ...string) { syncLog("warn", msg, kv...) },
		Rest:   settingsRest})
	ctl.Changed = func(key string, by settingsctl.Actor, via string) {
		f.sync.Changed(key, settingsync.Who{Account: by.Account, AtOnce: via == settingsctl.ViaSettingsChat})
	}
	ctl.WhereOf = f.where
	ctl.Everywhere = func(key string) bool { return f.travels() && f.sync.Everywhere(key) }
	return f
}

// settingsRest is how long to wait after a failure that another try does not help; 0 is as after any other.
func settingsRest(err error) time.Duration {
	switch agent.SafeCode(err) {
	case agent.SettingsOlder:
		return 30 * time.Minute
	case hubproto.CodeSettingsNoOwner:
		// It takes somebody who gives the machine an owner.
		return 10 * time.Minute
	case agent.SettingsNoHub, agent.SettingsObserve, agent.SafeKillSwitch, agent.SafeRelink, agent.SafeOwnerOff:
		return time.Minute
	}
	return 0
}

func settingsSwitch(dataDir string) followSwitch {
	return followSwitch{dataDir: dataDir, file: "settings-sync-switch", env: "RUNTIME_SETTINGS_SYNC"}
}

func unknownValue(ok bool) error {
	if ok {
		return nil
	}
	return errors.New(locale.Pick("this version of harnessly does not know the value", "эта версия harnessly не знает такого значения"))
}

// followItem is a setting of the catalog as the sync takes it.
func followItem(it settingsctl.Item) settingsync.Item {
	w := it.Follow
	out := settingsync.Item{Key: it.Key, Default: w.Default, Get: w.Get, Take: w.Take, Widens: w.Widens, Pinned: w.Pinned}
	if out.Get == nil {
		out.Get = it.Get
	}
	if out.Take == nil {
		out.Take = it.Set
	}
	out.Fits = func(v string) error {
		if v == w.Default {
			return nil
		}
		if w.Fits != nil {
			if err := w.Fits(v); err != nil {
				return err
			}
		}
		// The effort after the model of a background task is no part of the catalog's value.
		value := v
		if strings.HasPrefix(it.Key, backgroundPrefix) {
			value, _, _ = strings.Cut(v, " ")
		}
		return unknownValue(it.Takes(value))
	}
	return out
}

// whoIn is who made a request a session of the page came with.
func whoIn(ctx context.Context) string {
	if p := design.PersonIn(ctx); p != "" {
		return hubproto.AccountTag(p)
	}
	return ""
}

// watching notes what the settings are now and gives what tells the sync the ones that became others.
func (f *settingsFollow) watching(keys ...string) func(account string) {
	if f == nil {
		return func(string) {}
	}
	before := map[string]string{}
	for _, k := range keys {
		before[k] = f.sync.Value(k)
	}
	return func(account string) {
		for _, k := range keys {
			if f.sync.Value(k) != before[k] {
				f.sync.Changed(k, settingsync.Who{Account: account})
			}
		}
	}
}

// moved is told of background tasks whose model was changed with an account that went away.
func (f *settingsFollow) moved(features ...string) {
	if f == nil {
		return
	}
	keys := make([]string, len(features))
	for i, id := range features {
		keys[i] = backgroundPrefix + id
	}
	f.sync.Moved(keys...)
}

// travels says whether the settings of this machine go with the person now: the hub answered, or did before.
func (f *settingsFollow) travels() bool {
	return f.on() && f.sync.Met() && !f.alone()
}

// alone says that this machine is in no hub.
func (f *settingsFollow) alone() bool {
	_, err := f.sync.Status()
	return agent.SafeCode(err) == agent.SettingsNoHub || err == nil && !f.sync.Met()
}

func (f *settingsFollow) turn(on bool) error {
	if err := f.set(on); err != nil {
		return err
	}
	f.sync.Soon()
	return nil
}

// where says where the value of a setting comes from, for the page and the CLI.
func (f *settingsFollow) where(key string) *settingsctl.Where {
	p, ok := f.sync.Place(key)
	if !ok {
		if why := staysOf(key); why != "" {
			return &settingsctl.Where{From: "stays", Text: why}
		}
		return nil
	}
	f.sync.Read()
	out := &settingsctl.Where{From: p.From}
	switch {
	case p.From == settingsync.FromPinned:
		out.Text = p.Why
		return out
	case !f.on():
		out.From, out.Text = settingsync.FromHere, locale.Pick("This machine: the settings do not follow you here.", "Эта машина: настройки за вами сюда не ходят.")
		return out
	case f.alone():
		out.From, out.Text = settingsync.FromHere, locale.Pick("This machine: it is in no hub.", "Эта машина: она не в хабе.")
		return out
	}
	if p.Chosen {
		out.Machine, out.At = p.Machine, p.At
	}
	others := ""
	if p.Chosen && p.From != settingsync.FromAll {
		value := p.Value
		if strings.HasPrefix(key, backgroundPrefix) {
			value, _, _ = strings.Cut(value, " ")
		}
		out.Others = f.ctl.LabelOf(key, value)
		others = locale.Pick(" On your other machines: ", " На других ваших машинах: ") + out.Others + "."
	}
	switch p.From {
	case settingsync.FromDefault:
		out.Text = locale.Pick("The default: you have not set it.", "По умолчанию: вы это не задавали.")
		out.Can = []string{settingsync.PutHere}
	case settingsync.FromAll:
		out.Text = locale.Pick("All your machines.", "Все ваши машины.")
		if p.Machine != "" {
			out.Text = locale.Pick("All your machines, set on "+p.Machine+".", "Все ваши машины, задано на "+p.Machine+".")
		}
		if p.Waits {
			out.Text = locale.Pick("All your machines; it goes to them once the hub answers.", "Все ваши машины; уйдёт на них, когда ответит хаб.")
		}
		out.Can = []string{settingsync.PutHere}
	case settingsync.FromLacks:
		out.Text = locale.Pick("The default: your choice does not work here, "+p.Why+".", "По умолчанию: ваш выбор здесь не работает, "+p.Why+".") + others
		out.Can = []string{settingsync.PutHere}
		if p.Instead {
			out.Text = locale.Pick("This machine's replacement: your choice does not work here, "+p.Why+".", "Замена на этой машине: ваш выбор здесь не работает, "+p.Why+".") + others
			out.Can = []string{settingsync.PutHere, settingsync.PutEverywhere}
		}
	case settingsync.FromOther:
		out.Text = locale.Pick("Only this machine: somebody else than its owner set it here.", "Только эта машина: здесь это задал не её владелец.") + others
	case settingsync.FromWord:
		out.Text = locale.Pick("Only this machine: such a change goes to the others only by your own word.", "Только эта машина: на другие такая правка уходит только по вашему слову.") + others
	case settingsync.FromHeld:
		out.Text = locale.Pick("Only this machine: it was set here before your settings went with you.", "Только эта машина: задано здесь до того, как настройки стали ходить за вами.") + others
		out.Can = []string{settingsync.PutEverywhere}
	default:
		out.Text = locale.Pick("Only this machine.", "Только эта машина.") + others
	}
	if out.Can == nil {
		out.Can = []string{settingsync.PutEverywhere}
		if p.Chosen {
			out.Can = append(out.Can, settingsync.PutBack)
		}
	}
	return out
}

// put is PUT <platform>/settings-catalog/<key>/where {to}: the person's word only, no agent has a way to it.
func (f *settingsFollow) put(w http.ResponseWriter, key, to, account string) bool {
	err := f.sync.Put(key, to, settingsync.Who{Account: account})
	switch {
	case errors.Is(err, settingsync.ErrNotOwner):
		secretJSON(w, http.StatusForbidden, map[string]string{"error": "not-owner",
			"message": locale.Pick("Only the owner of this machine sets it for all their machines.", "Задать это для всех своих машин может только владелец этой машины.")})
		return false
	case err != nil:
		secretJSON(w, http.StatusBadRequest, map[string]string{"error": "bad-request", "message": settingsMessage("")})
		return false
	}
	f.ctl.Touch()
	return true
}

// served says whether there is a hub to follow the person through, as far as is known.
func (f *settingsFollow) served() bool { return f != nil && (!f.on() || !f.alone()) }

// view is the sync as Settings → Machines shows it; nil on a machine that is in no hub.
func (f *settingsFollow) view() *syncView {
	if !f.served() {
		return nil
	}
	_, pinned := f.pinned()
	out := &syncView{On: f.on(), Pinned: pinned, Here: []syncLeft{}, Waiting: []syncLeft{}}
	at, err := f.sync.Status()
	if !at.IsZero() {
		out.At = at.UnixMilli()
	}
	if !out.On {
		out.State, out.Message = syncOff, locale.Pick("Off: the settings of harnessly on this machine are its own.", "Выключена: настройки harnessly на этой машине свои.")
		if pinned {
			out.Message = pinnedWords(f.env)
		}
		return out
	}
	for _, it := range f.ctl.Items {
		// The settings that follow alone: the switch of this very sync is in the catalog too, and its state is this view.
		if it.Follow == nil || it.Shown != nil && !it.Shown() {
			continue
		}
		where := f.where(it.Key)
		left := syncLeft{ID: it.Key, Name: it.Title, Reason: where.From, Message: where.Text}
		switch where.From {
		case settingsync.FromLacks:
			out.Waiting = append(out.Waiting, left)
		case settingsync.FromHere, settingsync.FromOther, settingsync.FromWord, settingsync.FromHeld, settingsync.FromPinned:
			out.Here = append(out.Here, left)
		}
	}
	switch {
	case err != nil:
		out.State, out.Message = settingsSyncWords(err)
	case at.IsZero():
		out.State, out.Message = syncStarting, locale.Pick("Your settings are being read from the hub.", "Ваши настройки читаются из хаба.")
	default:
		out.State, out.Message = syncOK, locale.Pick("The settings of harnessly are the same on all your machines.", "Настройки harnessly одинаковы на всех ваших машинах.")
	}
	return out
}

func settingsSyncWords(err error) (state, message string) {
	switch agent.SafeCode(err) {
	case agent.SettingsOlder:
		return syncOlder, locale.Pick("The hub, or the agent of this machine, is of an earlier version and does not keep settings yet. They stay as they are here.",
			"Хаб или агент этой машины прежней версии и ещё не хранит настройки. Здесь они остаются как есть.")
	case agent.SettingsObserve:
		return syncRefusal, locale.Pick("The link of this machine to the hub only watches (AGENT_HUB_SETTINGS is not set).", "Связь этой машины с хабом только наблюдает (не задан AGENT_HUB_SETTINGS).")
	case agent.SafeKillSwitch:
		return syncRefusal, locale.Pick("The machine agent is switched off here (the kill switch), so your settings are neither read nor written.",
			"Агент машины здесь выключен (аварийный выключатель), поэтому ваши настройки не читаются и не пишутся.")
	case agent.SafeRelink, agent.SafeOwnerOff:
		return hubSyncWords(err, "")
	case hubproto.CodeSettingsNoOwner:
		return syncRefusal, locale.Pick("In the hub this machine has no owner whose settings it could take: it has none, or they left its space. The settings here stay as they are until it has one.",
			"В хабе у этой машины нет владельца, чьи настройки она могла бы взять: его нет или он вышел из её пространства. Пока он не появится, настройки здесь остаются как есть.")
	case agent.SettingsAway:
		return syncAway, locale.Pick("The hub does not answer. The sync goes on by itself once it does.", "Хаб не отвечает. Синхронизация продолжится сама, когда он ответит.")
	}
	return syncFailure, locale.Pick("The last sync did not go through. It is tried again by itself.", "Последняя синхронизация не прошла. Она повторится сама.")
}

// settingsSyncItem is the switch in the catalog.
func settingsSyncItem(d deps) settingsctl.Item {
	sw := settingsSwitch(d.DataDir)
	return settingsctl.Item{Key: "sync.settings", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindBool,
		Title: locale.Pick("Settings of harnessly on all my machines", "Настройки harnessly на всех моих машинах"),
		Description: locale.Pick("A setting of harnessly changed here is changed on your other machines too, and the other way round; each setting by itself, the later change wins. A setting may stay on one machine only (Settings).",
			"Настройка harnessly, изменённая здесь, меняется и на других ваших машинах, и наоборот: каждая сама по себе, побеждает более поздняя правка. Отдельную настройку можно оставить только на одной машине (в настройках)."),
		Shown: func() bool { return settingsFollowOf(d.DataDir).served() },
		State: func() []string {
			if v := settingsFollowOf(d.DataDir).view(); v != nil {
				return v.lines()
			}
			return nil
		},
		Get: func() (string, error) { return boolOnOff(sw.on()), nil },
		Set: func(v string) error {
			if f := settingsFollowOf(d.DataDir); f != nil {
				return f.turn(v == settingsctl.On)
			}
			return sw.set(v == settingsctl.On)
		}}
}
