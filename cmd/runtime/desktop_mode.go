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
	"github.com/ly-solutions/harnessly/internal/agents"
	"github.com/ly-solutions/harnessly/internal/desktoprelay"
	"github.com/ly-solutions/harnessly/internal/gate"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"github.com/ly-solutions/harnessly/internal/sameorigin"
	"github.com/ly-solutions/harnessly/internal/wire"
)

var desktopChatID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

type desktopLaunches struct {
	dataDir string
	mu      sync.Mutex
	relays  map[string]*desktoprelay.Relay
}

func (d *desktopLaunches) path(chat, ext string) string {
	return filepath.Join(d.dataDir, "desktop-tools", chat+ext)
}

func (d *desktopLaunches) target(chat string) string {
	if !desktopChatID.MatchString(chat) {
		return ""
	}
	target, _ := os.ReadFile(d.path(chat, ".device"))
	return strings.TrimSpace(string(target))
}

func (d *desktopLaunches) selectDevice(chat, device string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if relay := d.relays[chat]; relay != nil {
		relay.Close()
		delete(d.relays, chat)
	}
	if device == "" {
		err := os.Remove(d.path(chat, ".device"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	return d.write(chat, ".device", []byte(device))
}

func (d *desktopLaunches) write(chat, ext string, data []byte) error {
	path := d.path(chat, ext)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (d *desktopLaunches) open(provider string, launch *agents.Launch) (*desktoprelay.Relay, string, error) {
	if d == nil || launch == nil || launch.ReadOnly {
		return nil, "", nil
	}
	chat := launch.Conversation
	d.mu.Lock()
	defer d.mu.Unlock()
	target := d.target(chat)
	if target == "" {
		return nil, "", nil
	}
	if len(launch.Apps) > 0 || launch.Profile != "" {
		return nil, "", errors.New("Mac tools are unavailable to app-restricted chats and alternate CLI profiles")
	}
	if active := d.relays[chat]; active != nil {
		active.Close()
		delete(d.relays, chat)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	relay, err := desktoprelay.Open(ctx, func(ctx context.Context, req hubproto.DeviceExecRequest) (hubproto.DeviceExecReply, error) {
		args, err := json.Marshal(req)
		if err != nil {
			return hubproto.DeviceExecReply{}, err
		}
		status, raw, err := agent.CallLocalContext(ctx, nil, d.dataDir, os.Getenv("RUNTIME_AGENT_TOKEN_HEADER"), agent.DevicesCallRoute,
			hubproto.DevicesCall{Device: target, Tool: hubproto.DeviceExecTransport, Params: args}, 25*time.Second)
		if err != nil {
			return hubproto.DeviceExecReply{}, err
		}
		if status != http.StatusOK {
			var refusal struct {
				Code    string `json:"error"`
				Message string `json:"message"`
			}
			if json.Unmarshal(raw, &refusal) == nil && refusal.Code != "" {
				return hubproto.DeviceExecReply{}, errors.New(refusal.Code + ": " + refusal.Message)
			}
			return hubproto.DeviceExecReply{}, errors.New("The paired Mac did not answer the executor call")
		}
		var response hubproto.DevicesCallAnswer
		var reply hubproto.DeviceExecReply
		if json.Unmarshal(raw, &response) != nil || json.Unmarshal(response.Result, &reply) != nil {
			return reply, errors.New("The Mac returned a malformed executor reply")
		}
		return reply, nil
	}, provider, chat)
	if err != nil {
		return nil, "", err
	}
	ext, body := ".url", []byte(relay.URL)
	if provider == "claude" {
		ext = ".mcp.json"
		body, _ = json.Marshal(map[string]any{"mcpServers": map[string]any{"mac-tools": map[string]string{
			"type": "http", "url": relay.URL,
		}}})
	}
	if err := d.write(chat, ext, body); err != nil {
		relay.Close()
		return nil, "", err
	}
	d.relays[chat] = relay
	return relay, d.path(chat, ext), nil
}

func (c *core) desktopModeRoute(d deps) gate.Route {
	prefix := platformAPI + "/desktop-mode/"
	return gate.Route{
		Match: func(r *http.Request) bool {
			return strings.HasPrefix(r.URL.Path, prefix) && (r.Method == http.MethodGet || r.Method == http.MethodPut)
		},
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sameorigin.Refuse(w, r) {
				return
			}
			if d.SessionOK == nil || !d.SessionOK(r) {
				peerJSON(w, http.StatusForbidden, map[string]string{"error": "A user session is required"})
				return
			}
			chat := strings.TrimPrefix(r.URL.Path, prefix)
			v := c.v2.Load()
			if v == nil || c.agents == nil || !desktopChatID.MatchString(chat) {
				http.NotFound(w, r)
				return
			}
			info, ok := v.rt.MoveInfo(chat)
			rec, exists := v.rt.Record(chat)
			if !ok || !exists {
				http.NotFound(w, r)
				return
			}
			if rec.Provider != "codex" && rec.Provider != "claude" {
				peerJSON(w, http.StatusOK, map[string]any{"devices": []any{}})
				return
			}
			mode := c.agents.desktop
			current := mode.target(chat)
			devices := []hubproto.DeviceInfo{}
			available, _ := desktopDeviceInventory(d.DataDir)(r.Context())
			for _, device := range available {
				if device.Executor || device.ID == current {
					devices = append(devices, device)
				}
			}
			if r.Method == http.MethodPut {
				var in struct {
					Device string `json:"device"`
				}
				if json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&in) != nil {
					peerJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid Mac selection"})
					return
				}
				if info.Busy {
					peerJSON(w, http.StatusConflict, map[string]string{"error": "Wait for the current turn to finish"})
					return
				}
				if in.Device != "" {
					valid := false
					for _, device := range devices {
						valid = valid || device.ID == in.Device && device.Online && device.Executor
					}
					if !valid {
						peerJSON(w, http.StatusConflict, map[string]string{"error": "Choose an online Mac with CLI tools enabled"})
						return
					}
				}
				if current != in.Device {
					result := v.rt.Do(r.Context(), "desktop-mode", wire.TerminalStopCmd{OpID: rand.Text(), ID: chat})
					if result.R == wire.ResultRefused {
						peerJSON(w, http.StatusConflict, map[string]string{"error": "Could not restart this chat's terminal for the new tool location"})
						return
					}
				}
				if err := mode.selectDevice(chat, in.Device); err != nil {
					peerJSON(w, http.StatusInternalServerError, map[string]string{"error": "Could not save this chat's Mac selection"})
					return
				}
				current = in.Device
			}
			w.Header().Set("Cache-Control", "no-store")
			peerJSON(w, http.StatusOK, map[string]any{"device": current, "devices": devices})
		}),
	}
}

func (a *coreAgents) codexDesktopLine(workspace, session string, fork bool, launch *agents.Launch) (string, bool, error) {
	relay, config, err := a.desktop.open("codex", launch)
	if err != nil || relay == nil {
		return "", err != nil, err
	}
	cfg := a.codexArgs
	cfg.ContainerSandbox = true // The independent Mac sandbox encloses the delegated executor.
	cfg.DesktopSandbox = ""
	copy := *launch
	copy.Input = ""
	start, _, err := cfg.RuntimeStart(workspace, session, &copy)
	if fork {
		start, _, err = cfg.ForkStart(workspace, session, &copy)
	}
	if err != nil {
		relay.Close()
		return "", true, err
	}
	var pieces []string
	if cfg.MCP.TokenEnv != "" {
		pieces = append(pieces, cfg.MCP.TokenEnv+`="$(cat `+agents.ShellQuote(filepath.Join(a.desktop.dataDir, "cli-token"))+`)"`)
	}
	pieces = append(pieces, `CODEX_EXEC_SERVER_URL="$(cat `+agents.ShellQuote(config)+`)"`)
	if start.Prefix != "" {
		pieces = append(pieces, start.Prefix)
	}
	pieces = append(pieces, "codex", "--cd", agents.ShellQuote(relay.Directory))
	for _, arg := range start.Args {
		pieces = append(pieces, agents.ShellQuote(arg))
	}
	return strings.Join(pieces, " "), true, nil
}

func (a *coreAgents) claudeDesktopLine(workspace, session string, launch *agents.Launch, prompts []string) (string, error) {
	relay, config, err := a.desktop.open("claude", launch)
	if err != nil {
		return "", err
	}
	cfg := a.claude
	if relay != nil {
		cfg.DesktopMCP = config
		instruction := "The mac-tools server executes on the selected Mac. Use its Bash, Read, Edit, Write, Glob and Grep tools. The working directory on that device is " + relay.Directory + "."
		if err := a.desktop.write(launch.Conversation, ".prompt.md", []byte(instruction)); err != nil {
			relay.Close()
			return "", err
		}
		prompts = append(prompts, a.desktop.path(launch.Conversation, ".prompt.md"))
	}
	if session != "" {
		return cfg.ResumeWithPrompts(session, workspace, launch, prompts)
	}
	return cfg.LaunchCommand(workspace, launch, prompts)
}
