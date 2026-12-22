package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ly-solutions/harnessly/internal/appstore"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/locale"
	"github.com/ly-solutions/harnessly/internal/settingsctl"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/profilesync"
	"github.com/ly-solutions/harnessly/internal/storelink"
)

// A deployment can pin the mode (including off). Otherwise each machine
// opts in separately, or starts with what the installation declared (hub_defaults.go) until the person chooses.
// The switch itself never travels in the profile.
func profileMode(dataDir string) bool {
	if mode, ok := os.LookupEnv("RUNTIME_PROFILE_SYNC"); ok {
		return strings.EqualFold(strings.TrimSpace(mode), "hub")
	}
	def := machineDefaults.Load().setting(hubproto.DefaultProfile)
	if profileLockedOff(def) {
		return false
	}
	if v, ok := personProfile(dataDir); ok {
		return v == settingsctl.On
	}
	return def.Applied && def.Value == hubproto.ValueOn
}

// personProfile is what the person chose on this machine; ok is false until they did.
func personProfile(dataDir string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(dataDir, "v2", "profile-sync"))
	if err != nil {
		return "", false
	}
	if string(b) == settingsctl.On {
		return settingsctl.On, true
	}
	return settingsctl.Off, true
}

// profileLockedOff: the installation turned the profile off for good, so there is nothing to choose.
func profileLockedOff(s machineSetting) bool {
	return s.Applied && s.Installation.Locked && s.Value == hubproto.ValueOff
}

func profileItem(dir string) settingsctl.Item {
	return settingsctl.Item{Key: "sync.profile", Section: locale.Pick("Machines", "Машины"), Kind: settingsctl.KindBool,
		Title: locale.Pick("Sync my agent profile", "Синхронизировать мой профиль агентов"),
		Description: locale.Pick("Share settings, skills, hooks and rules with your other trusted machines through the hub. Each machine keeps its own Claude login.",
			"Синхронизировать настройки, навыки, хуки и правила через хаб на своих доверенных машинах. Вход в подписку Claude остаётся отдельным на каждой машине."),
		Shown: func() bool {
			_, fixed := os.LookupEnv("RUNTIME_PROFILE_SYNC")
			l := linked.Load()
			return !fixed && l != nil && l.Kind() == storelink.KindHub && !profileLockedOff(machineDefaults.Load().setting(hubproto.DefaultProfile))
		},
		Get: func() (string, error) { return boolOnOff(profileMode(dir)), nil },
		Set: func(v string) error {
			return appstore.WriteFileAtomic(filepath.Join(dir, "v2", "profile-sync"), []byte(v))
		}}
}

func startProfileSync(ctx context.Context, l *storelink.Link, dataDir string) func() {
	if l == nil || l.Kind() != storelink.KindHub {
		return func() {}
	}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		var stop func()
		for {
			if profileMode(dataDir) {
				if stop == nil {
					stop = runProfile(run, l, dataDir)
				}
			} else if stop != nil {
				stop()
				stop = nil
			}
			select {
			case <-run.Done():
				if stop != nil {
					stop()
				}
				return
			case <-tick.C:
			}
		}
	}()
	return func() { cancel(); <-done }
}

func runProfile(ctx context.Context, l *storelink.Link, dataDir string) func() {
	home, err := os.UserHomeDir()
	if err != nil || home == "" || home == "/" {
		slog.Warn("profile: no HOME to sync", "err", err)
		return func() {}
	}
	var workspace string
	for _, k := range []string{"RUNTIME_PROFILE_WORKSPACE", "RUNTIME_WORKSPACE"} {
		if workspace = os.Getenv(k); workspace != "" {
			break
		}
	}
	state := strings.TrimSpace(os.Getenv("RUNTIME_PROFILE_STATE_DIR"))
	if state != "" && !filepath.IsLocal(state) {
		slog.Warn("profile: RUNTIME_PROFILE_STATE_DIR must be a folder under HOME, the default is used", "dir", state)
		state = ""
	}
	run, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		profilesync.Run(run, profilesync.Options{Portable: os.Getenv("RUNTIME_PROFILE_SYNC") == "", Home: home, Workspace: workspace, State: state,
			LocalKeys: splitList(os.Getenv("RUNTIME_PROFILE_LOCAL_KEYS")), Claude: os.Getenv("RUNTIME_PROFILE_CLAUDE"),
			Safe:   agent.LocalSafe{DataDir: dataDir, TokenHeader: os.Getenv("RUNTIME_AGENT_TOKEN_HEADER")},
			Folder: agent.SafeOwnFolder, Link: l, Log: slog.Default()})
	}()
	return func() {
		stop()
		<-done
	}
}
