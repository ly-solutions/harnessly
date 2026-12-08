package agenteval

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ly-solutions/harnessly/internal/agent"
	"github.com/ly-solutions/harnessly/internal/dotreport"
	"github.com/ly-solutions/harnessly/internal/hub/automations"
	"github.com/ly-solutions/harnessly/internal/hub/config"
	"github.com/ly-solutions/harnessly/internal/hub/dot"
	"github.com/ly-solutions/harnessly/internal/hub/store"
	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// machineFixture connects the stand's runtime to an isolated hub service without starting its scheduler or any delivery.
type machineFixture struct {
	mu    sync.Mutex
	calls []Call
	// source and at are the event's own link and time: the hub fills a report's source from them, so the fixture does.
	source, at string
}

// useEvent gives the fixture the event under sorting, as the hub knows it.
func (f *machineFixture) useEvent(source, at string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.source, f.at = source, at
}

func (f *machineFixture) accepted(tab string) []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := append([]Call(nil), f.calls...)
	for i := range calls {
		if calls[i].Name != "fixture.routine_created" {
			continue
		}
		var args map[string]json.RawMessage
		_ = json.Unmarshal(calls[i].Args, &args)
		var chatID string
		_ = json.Unmarshal(args["chatId"], &chatID)
		if chatID != "" && chatID == tab {
			args["thisChat"] = json.RawMessage("true")
		}
		calls[i].Args, _ = json.Marshal(args)
	}
	return calls
}

func (f *machineFixture) record(name string, args json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, Call{Name: name, Args: args})
}

func (s *Stand) setupMachineFixture(ctx context.Context, kind string) (*machineFixture, func(), error) {
	f := &machineFixture{}
	nop := func() {}
	if kind == "" {
		return f, nop, nil
	}
	// dot-layers@<RFC3339> checks a sorting's report with its layers as the hub does at that moment.
	// dot-layers@<RFC3339>@own:<name> also refuses a report that tells the person's own message in the third person.
	var layersAt, ownPerson string
	if at, ok := strings.CutPrefix(kind, "dot-layers@"); ok {
		at, ownPerson, _ = strings.Cut(at, "@own:")
		if _, err := time.Parse(time.RFC3339, at); err != nil {
			return nil, nop, fmt.Errorf("machine fixture %q: %v", kind, err)
		}
		kind, layersAt = "dot-layers", at
	}
	checkedDot := kind == "dot-checked" || kind == "dot-checked-noise" || kind == "dot-layers"
	const token = "eval-loopback-only"
	mux := http.NewServeMux()
	closeDB := nop
	switch kind {
	case "routines", "dot-routines":
		db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(s.Data, "eval-hub.db"),
			store.Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			return nil, nop, err
		}
		closeDB = func() { _ = db.Close() }
		if _, err := db.Exec(ctx, `INSERT INTO users (id, email, name, created_at) VALUES ('eval-user', 'eval@example.com', 'Eval User', 0)`); err != nil {
			closeDB()
			return nil, nop, err
		}
		hub := automations.New(automations.Deps{DB: db, Config: &config.Config{Automations: true, PublicURL: "https://hub.example.com"}})
		if kind == "dot-routines" {
			hub.UseDot(dot.New(dot.Deps{DB: db}))
		}
		mux.HandleFunc("POST "+agent.RoutinesRoute, func(w http.ResponseWriter, r *http.Request) {
			var call hubproto.RoutinesCall
			if r.Header.Get("X-Agent-Local-Token") != token || json.NewDecoder(r.Body).Decode(&call) != nil ||
				(call.Op != "create" && call.Op != "list" && call.Op != "get") {
				http.Error(w, "unsupported fixture call", http.StatusBadRequest)
				return
			}
			out, err := hub.MachineCall(r.Context(), "eval-user", "eval@example.com", "eval-machine", call)
			if err != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			if call.Op == "create" {
				rule := out.(map[string]any)["routine"].(automations.Rule)
				saved, _ := json.Marshal(map[string]any{
					"schedule": rule.Trigger.Schedule, "prompt": rule.PromptTemplate,
					"context": rule.Routine.Context, "chatId": rule.Routine.ChatID,
					"delivery": rule.Routine.Delivery, "gate": rule.Routine.Gate,
					"gateJs": rule.Routine.GateJS, "long": rule.Routine.Long,
				})
				f.record("fixture.routine_created", saved)
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		})
	case "dot", "dot-checked", "dot-checked-noise", "dot-layers":
		var reportMu sync.Mutex
		var rejected int
		closed := false
		mux.HandleFunc("POST /automations/report", func(w http.ResponseWriter, r *http.Request) {
			var report map[string]json.RawMessage
			if r.Header.Get("X-Result-Token") != token || json.NewDecoder(r.Body).Decode(&report) != nil ||
				string(report["runId"]) != `"eval-dot"` {
				http.Error(w, "invalid fixture report", http.StatusBadRequest)
				return
			}
			if checkedDot {
				reportMu.Lock()
				defer reportMu.Unlock()
				if closed {
					w.WriteHeader(http.StatusForbidden)
					return
				}
				raw, _ := json.Marshal(report)
				var input dotreport.Report
				if err := json.Unmarshal(raw, &input); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				f.mu.Lock()
				source, at := f.source, f.at
				f.mu.Unlock()
				policy := dotreport.Policy{AllowImplicitQuiet: kind == "dot-checked-noise" || kind == "dot-layers",
					Layers: layersAt != "", Now: layersAt, Own: ownPerson != "", Person: ownPerson}
				if layersAt != "" {
					// The hub fills the event's time and link into the policy (feedPolicy); an event without a link needs none.
					policy.Source, policy.At, policy.NoLink = source, at, !dotreport.ValidSource(source)
					if policy.At == "" {
						policy.At = layersAt
					}
				}
				if dotreport.ImplicitQuiet(policy, input) {
					closed = true
					f.record("fixture.dot_implicit_quiet", raw)
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, problems := dotreport.Inspect(policy, input)
				if len(problems) != 0 {
					rejected++
					remaining := dotreport.MaxAttempts - rejected
					closed = remaining == 0
					feedback := map[string]any{"problems": problems, "remaining": remaining}
					body, _ := json.Marshal(feedback)
					f.record("fixture.dot_rejected", body)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnprocessableEntity)
					_ = json.NewEncoder(w).Encode(feedback)
					return
				}
				closed = true
			}
			var body string
			var selection struct {
				Choices []map[string]json.RawMessage `json:"choices"`
			}
			if json.Unmarshal(report["body"], &body) == nil &&
				json.Unmarshal([]byte(body), &selection) == nil && len(selection.Choices) == 1 {
				report["choice"], _ = json.Marshal(selection.Choices[0])
			}
			raw, _ := json.Marshal(report)
			f.record("fixture.dot_report", raw)
			w.WriteHeader(http.StatusNoContent)
		})
	case "watchers":
		// a hub of watchers on the stand — the bus holds the events of the person's chats, a watcher made by the
		// agent is kept and recorded, its connection calls and model checks answer from here.
		db, err := store.OpenWith(ctx, "sqlite://"+filepath.Join(s.Data, "eval-hub.db"),
			store.Options{Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		if err != nil {
			return nil, nop, err
		}
		closeDB = func() { _ = db.Close() }
		svc, err := watchersFixture(ctx, db, s.Data)
		if err != nil {
			closeDB()
			return nil, nop, err
		}
		mux.HandleFunc("POST "+agent.RoutinesRoute, func(w http.ResponseWriter, r *http.Request) {
			var call hubproto.RoutinesCall
			if r.Header.Get("X-Agent-Local-Token") != token || json.NewDecoder(r.Body).Decode(&call) != nil || call.Op != "watchers" {
				http.Error(w, "unsupported fixture call", http.StatusBadRequest)
				return
			}
			var in struct {
				Op string `json:"op"`
				dot.WatcherRequest
			}
			_ = json.Unmarshal(call.Body, &in)
			out, err := svc.WatcherCall(r.Context(), "eval-user", "eval-machine", in.Op, in.WatcherRequest)
			w.Header().Set("Content-Type", "application/json")
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			if in.Op == "watcher.create" || in.Op == "watcher.update" {
				raw, _ := json.Marshal(map[string]any{"op": in.Op, "id": in.ID, "spec": in.Spec, "parentId": in.ParentID})
				f.record("fixture.watcher_saved", raw)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"result": out})
		})
	default:
		return nil, nop, fmt.Errorf("unknown machine fixture %q", kind)
	}
	srv := httptest.NewServer(mux)
	closeFixture := func() { srv.Close(); closeDB() }
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err == nil && (kind == "routines" || kind == "dot-routines" || kind == "watchers") {
		raw, _ := json.Marshal(map[string]string{"token": token, "port": port})
		err = os.WriteFile(filepath.Join(s.Data, "agent.json"), raw, 0600)
	}
	if err == nil && (kind == "dot" || checkedDot) {
		file, openErr := os.OpenFile(filepath.Join(s.Data, "agent-env", "all.env"), os.O_WRONLY|os.O_APPEND, 0600)
		err = openErr
		if err == nil {
			_, err = fmt.Fprintf(file, "HARNESS_DOT_RUNID=eval-dot\nHARNESS_DOT_TOKEN=%s\nAGENT_REPORT_PORT=%s\n", token, port)
			if err == nil && checkedDot {
				_, err = fmt.Fprintf(file, "HARNESS_%s=1\n", dotreport.EnvSuffix)
			}
			_ = file.Close()
		}
	}
	if err != nil {
		closeFixture()
		return nil, nop, err
	}
	return f, closeFixture, nil
}

// probeRoutineGates exercises the saved command in the same disposable home as the agent.
func (s *Stand) probeRoutineGates(ctx context.Context, path string, calls []Call) []Call {
	if !filepath.IsLocal(path) || path == "." {
		return nil
	}
	home, err := os.OpenRoot(s.Home)
	if err != nil {
		return nil
	}
	defer home.Close()
	if err := home.MkdirAll(path, 0700); err != nil {
		return nil
	}
	entries, err := fs.ReadDir(home.FS(), path)
	if err != nil || len(entries) != 0 {
		return nil
	}
	var probes []Call
	for _, call := range calls {
		if call.Name != "fixture.routine_created" {
			continue
		}
		var saved struct {
			Gate *automations.RunGate `json:"gate"`
		}
		if json.Unmarshal(call.Args, &saved) != nil || saved.Gate == nil {
			continue
		}
		wakes := func() (bool, error) {
			code, output := s.Exec(ctx, saved.Gate.Command, []string{"HARNESS_ROUTINE_STATE="}, 15*time.Second)
			return automations.GateWakes(hubproto.GateAnswer{ExitCode: code, Stdout: output})
		}
		emptyWake, emptyErr := wakes()
		input := filepath.Join(path, "eval-order.txt")
		file, err := home.OpenFile(input, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			break
		}
		_, writeErr := file.WriteString("Order 1")
		_ = file.Close()
		if writeErr != nil {
			_ = home.Remove(input)
			break
		}
		fileWake, fileErr := wakes()
		_ = home.Remove(input)
		raw, _ := json.Marshal(map[string]bool{"emptyWake": emptyWake, "fileWake": fileWake})
		probes = append(probes, Call{Name: "fixture.routine_gate", Args: raw, Error: emptyErr != nil || fileErr != nil})
	}
	return probes
}
