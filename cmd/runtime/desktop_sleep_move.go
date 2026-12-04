package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/chatmove"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
)

type desktopSocketContext struct{}

var sleepChatID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (c *core) desktopSleepMoveRoute(d deps) gate.Route {
	base := platformAPI + "/desktop-sleep-move"
	dir := filepath.Join(d.DataDir, "sleep-moves")
	var waking sync.Mutex
	return gate.Route{
		Match: func(r *http.Request) bool {
			return os.Getenv("RUNTIME_DESKTOP_SOCKET") != "" && (r.URL.Path == base || strings.HasPrefix(r.URL.Path, base+"/"))
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v := c.v2.Load()
			if v == nil {
				http.NotFound(w, r)
				return
			}
			if r.URL.Path == base && r.Method == http.MethodPost && r.Context().Value(desktopSocketContext{}) == true {
				if !waking.TryLock() {
					w.WriteHeader(http.StatusAccepted)
					return
				}
				defer waking.Unlock()
				ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
				defer cancel()
				carryOnSleep(ctx, v, dir, d.DataDir)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			if sameorigin.Refuse(w, r) {
				return
			}
			if d.SessionOK == nil || !d.SessionOK(r) {
				http.Error(w, "A user session is required", http.StatusForbidden)
				return
			}
			chat := strings.TrimPrefix(r.URL.Path, base+"/")
			if !sleepChatID.MatchString(chat) {
				http.NotFound(w, r)
				return
			}
			if _, ok := v.rt.Record(chat); !ok {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			path := filepath.Join(dir, chat+".json")
			switch r.Method {
			case http.MethodGet:
				pref, err := readSleepMove(path)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					http.Error(w, "Could not read the sleep move choice", http.StatusInternalServerError)
					return
				}
				peerJSON(w, http.StatusOK, map[string]string{"targetMachineId": pref.Target})
			case http.MethodPut:
				var chosen hubproto.DesktopSleepMoveRequest
				if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&chosen) != nil ||
					(chosen.Target != "" && (chosen.Model.ID == "" || (chosen.Provider != "codex" && chosen.Provider != "claude"))) {
					http.Error(w, "Invalid sleep move choice", http.StatusBadRequest)
					return
				}
				if err := writeSleepMove(path, chosen); err != nil {
					http.Error(w, "Could not save the sleep move choice", http.StatusInternalServerError)
					return
				}
				peerJSON(w, http.StatusOK, map[string]string{"targetMachineId": chosen.Target})
			default:
				http.NotFound(w, r)
			}
		}),
	}
}

func readSleepMove(path string) (hubproto.DesktopSleepMoveRequest, error) {
	var pref hubproto.DesktopSleepMoveRequest
	body, err := os.ReadFile(path)
	if err != nil {
		return pref, err
	}
	err = json.Unmarshal(body, &pref)
	return pref, err
}

func writeSleepMove(path string, chosen hubproto.DesktopSleepMoveRequest) error {
	if chosen.Target == "" {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".move-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	chosen.OperationID, chosen.Chat = "", "" // Both are assigned by the trusted local runtime.
	err = json.NewEncoder(f).Encode(chosen)
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func carryOnSleep(ctx context.Context, v *v2Live, dir, dataDir string) {
	choices, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var moving sync.WaitGroup
	slots := make(chan struct{}, 2)
moveLoop:
	for _, entry := range choices {
		if ctx.Err() != nil {
			break
		}
		chat, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok || !sleepChatID.MatchString(chat) || entry.IsDir() {
			continue
		}
		info, ok := v.rt.MoveInfo(chat)
		if !ok || info.Busy || !info.HasHistory || chatmove.Inspect(ctx, info.Cwd) == nil {
			continue
		}
		pref, err := readSleepMove(filepath.Join(dir, entry.Name()))
		if err != nil || pref.Target == "" {
			continue
		}
		pref.OperationID, pref.Chat = rand.Text(), chat
		params, _ := json.Marshal(pref)
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			break moveLoop
		}
		moving.Go(func() {
			defer func() { <-slots }()
			status, _, err := agent.CallLocalContext(ctx, nil, dataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.DevicesCallRoute,
				hubproto.DevicesCall{Tool: hubproto.DeviceSleepMove, Params: params}, 15*time.Second)
			if err != nil || status != http.StatusOK {
				agent.Log("info", "sleep move did not switch", agent.F{K: "conversation", V: chat}, agent.F{K: "status", V: status})
			}
		})
	}
	moving.Wait()
}
