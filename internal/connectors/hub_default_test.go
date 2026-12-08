package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ly-solutions/harnessly/internal/hubproto"
	"strings"
	"testing"
)

type defaultHub struct {
	HubLink
	down       bool
	moved      int
	keys       map[string]string
	lostReply  bool
	lastCreate bool
	approved   int
	args       map[string]string
}

func (h *defaultHub) PutSecret(_ context.Context, k, v string) error {
	if h.down {
		return errors.New("test: offline")
	}
	h.keys[k] = v
	return nil
}
func (h *defaultHub) Cutover(_ context.Context, c hubproto.Cutover) (hubproto.CutoverAnswer, error) {
	if h.down {
		return hubproto.CutoverAnswer{}, errors.New("offline")
	}
	h.moved++
	h.lastCreate = c.NewSource
	if h.lostReply {
		return hubproto.CutoverAnswer{}, errors.New("lost response")
	}
	return hubproto.CutoverAnswer{Connection: "conn_one"}, nil
}
func (h *defaultHub) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	return []hubproto.RemoteConn{{ID: "conn_one", Mine: true, Name: "test", Connector: "test", Kind: "connector", Version: 7}}, nil
}
func (h *defaultHub) ApprovedAction(_ context.Context, rc hubproto.RemoteConn, proposal, chat, action string, args map[string]string) (string, error) {
	if rc.Version != 7 || chat != "on-A" || proposal == "" || action != "send" {
		return "", errors.New("wrong grant")
	}
	h.approved++
	h.args = args
	return "sent", nil
}
func TestNewSourcePendingSurvivesRestart(t *testing.T) {
	reset()
	prev := MovableConnectors
	MovableConnectors = append(append([]string{}, prev...), "test")
	defer func() { MovableConnectors = prev }()
	dir := t.TempDir()
	safe := &memSafe{m: map[string]string{}}
	h := &defaultHub{down: true, keys: map[string]string{}}
	s := newSvc(t, dir, safe)
	s.Hub = h
	vals := map[string]string{"host": "example.com", "password": "right"}
	ctx := context.Background()
	legacy, err := s.ConnectNew(ctx, "test", "legacy", vals, false)
	if err != nil || legacy.HubPending {
		t.Fatalf("legacy: %+v %v", legacy, err)
	}
	c, err := s.ConnectNew(ctx, "test", "new", vals, true)
	if err != nil || !c.HubPending || c.HubError != "waiting_for_hub" || c.HubID != "" {
		t.Fatalf("pending: %+v %v", c, err)
	}
	s = newSvc(t, dir, safe)
	s.Hub = h
	h.down = false
	got, err := s.Get(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	got = s.finishHubCreate(ctx, got)
	if got.HubPending || got.HubID != "conn_one" || h.moved != 1 || len(h.keys) != 1 {
		t.Fatalf("retry: %+v, moves %d", got, h.moved)
	}
	if _, err = s.ToHub(ctx, legacy.ID, false); err == nil {
		t.Fatal("legacy credentials moved without consent")
	}
}
func TestHubActionRunsDirectlyByDefault(t *testing.T) {
	s := newSvc(t, t.TempDir(), nil)
	h := &defaultHub{}
	s.Hub = h
	args := map[string]string{"to": "one", "text": "hello"}
	p, err := s.ProposeRouted(context.Background(), "conn_one", "send", args, "reason", By{Conv: "on-A"})
	if err != nil || p.State != Done || p.Conv != "on-A" || h.approved != 1 || h.args["to"] != "one" {
		t.Fatalf("direct routed %+v approved=%d %v", p, h.approved, err)
	}
}

func TestHubActionApprovalStaysOnCaller(t *testing.T) {
	s := newSvc(t, t.TempDir(), nil)
	s.ConfirmActions = func() bool { return true }
	h := &defaultHub{}
	s.Hub = h
	args := map[string]string{"to": "one", "text": "hello"}
	p, err := s.ProposeRouted(context.Background(), "conn_one", "send", args, "reason", By{Conv: "on-A"})
	if err != nil || p.State != Waiting || p.Conv != "on-A" || h.approved != 0 {
		t.Fatalf("proposal %+v %v", p, err)
	}
	args["to"] = "other"
	got, err := s.Answer(context.Background(), p.ID, true)
	if err != nil || got.State != Done || h.approved != 1 || h.args["to"] != "one" {
		t.Fatalf("approval %+v %v", got, err)
	}
	if _, err = s.Answer(context.Background(), p.ID, true); err == nil || h.approved != 1 {
		t.Fatal("repeated execution")
	}
}
func TestNativeReadCannotRunAction(t *testing.T) {
	s := newSvc(t, t.TempDir(), nil)
	b := hubproto.Binding{Kind: "connector", Config: map[string]string{"connector": "test", hubproto.ConfigOriginID: "cx-test"}, Connection: "conn_one", Epoch: 1, Version: 2}
	m := s.Managed()
	m.conns = map[string]*mconn{b.Connection: {b: b, srcs: map[string]*msrc{"one": {in: Instance{Connector: "test"}}}}}
	if _, err := m.NativeRead(context.Background(), b, "send", nil); err == nil {
		t.Fatal("write exposed as read")
	}
	tools := NativeReadTools(b)
	if len(tools) != 1 || tools[0].Name != "message" {
		t.Fatalf("catalog %+v", tools)
	}
	out, err := m.NativeRead(context.Background(), b, "message", json.RawMessage(`{"id":"one"}`))
	if err != nil || !strings.Contains(string(out), "1 message") {
		t.Fatalf("read: %s %v", out, err)
	}
	b.Version++
	if _, err = m.NativeRead(context.Background(), b, "message", nil); err == nil {
		t.Fatal("stale binding executed")
	}
}

func TestHubDefaultLostManualTransferResumesOriginalOperation(t *testing.T) {
	reset()
	prev := MovableConnectors
	MovableConnectors = append(append([]string{}, prev...), "test")
	defer func() { MovableConnectors = prev }()
	dir := t.TempDir()
	safe := &memSafe{m: map[string]string{}}
	h := &defaultHub{keys: map[string]string{}, lostReply: true}
	s := newSvc(t, dir, safe)
	s.Hub = h
	ctx := context.Background()
	c, err := s.ConnectNew(ctx, "test", "manual", map[string]string{"host": "example.com", "password": "right"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ToHub(ctx, c.ID, true); err == nil {
		t.Fatal("expected lost reply")
	}
	s = newSvc(t, dir, safe)
	s.Hub = h
	c, err = s.Get(c.ID)
	if err != nil || !c.HubPending || !c.HubLegacyMove || h.lastCreate {
		t.Fatal("legacy worker not fenced across restart", err)
	}
	h.lostReply = false
	c = s.finishHubCreate(ctx, c)
	if c.HubPending || c.HubLegacyMove || h.lastCreate || c.HubID != "conn_one" {
		t.Fatal("incorrect resumed transfer", c)
	}
}
