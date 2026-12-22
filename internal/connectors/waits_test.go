package connectors

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

// qrConn signs in on the page after its check, as a Telegram account does: the sign-in leaves a file in its folder.
type qrConn struct{ testConn }

var qrStarted int

func (qrConn) Spec() Spec {
	return Spec{ID: "test-qr", Kind: Chat, Title: T("QR account", "QR-аккаунт"),
		Fields: []Field{{ID: "password", Type: FieldPassword, Secret: true, Label: T("Password", "Пароль")}},
		Events: []string{"chat.message"}, SignIn: T("Scan the code", "Отсканируйте код")}
}

func (qrConn) done(in Instance) bool {
	_, err := os.Stat(filepath.Join(in.Dir, "session"))
	return err == nil
}

func (c qrConn) Next(_ context.Context, in Instance) (Step, bool) {
	qrStarted++
	return Step{Text: T("Scan", "Сканируйте"), Image: "data:image/png;base64,AA=="}, !c.done(in)
}

func (c qrConn) Waits(in Instance) (Text, bool) {
	return T("Not signed in: scan the code", "Вход не выполнен"), !c.done(in)
}

// lateHub takes the connection at once, but its assignment has not reached this machine yet.
type lateHub struct {
	defaultHub
	machine string
}

func (h *lateHub) Catalog(context.Context) ([]hubproto.RemoteConn, error) {
	return []hubproto.RemoteConn{{ID: "conn_one", Mine: true, Connector: "test-qr", Kind: "connector", Machine: h.machine}}, nil
}

func init() { Register(qrConn{}) }

func qrService(t *testing.T, h HubLink) (*Service, Conn) {
	t.Helper()
	reset()
	prev := MovableConnectors
	MovableConnectors = append(append([]string{}, prev...), "test-qr")
	t.Cleanup(func() { MovableConnectors = prev })
	s := newSvc(t, t.TempDir(), &memSafe{m: map[string]string{}})
	s.Hub = h
	c, err := s.ConnectNew(t.Context(), "test-qr", "", map[string]string{"password": "right"}, true)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

// The page asks again only while a connection has a step: without one here the QR code never came until a reload.
func TestSignInStepStaysWhileTheHubAssignsTheConnection(t *testing.T) {
	h := &lateHub{defaultHub: defaultHub{keys: map[string]string{}}}
	s, c := qrService(t, h)
	if c.HubID != "conn_one" || c.Next == nil || !strings.Contains(c.Next.Text.En, "assign") || c.Next.Image != "" {
		t.Fatalf("created: %+v next %+v", c, c.Next)
	}
	views, err := s.Views(t.Context())
	if err != nil || len(views) != 1 || views[0].Next == nil {
		t.Fatalf("listed: %+v %v", views, err)
	}
	// Signed in already (a restart before the assignment comes back): nothing to ask.
	dir := s.dataDir(c.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if views, _ = s.Views(t.Context()); views[0].Next != nil {
		t.Fatalf("a signed-in account asks to sign in: %+v", views[0].Next)
	}
}

func TestSignInStepIsNotPromisedForAnotherMachine(t *testing.T) {
	h := &lateHub{defaultHub: defaultHub{keys: map[string]string{}}, machine: "m_other"}
	s, _ := qrService(t, h)
	views, err := s.Views(t.Context())
	if err != nil || views[0].Next != nil {
		t.Fatalf("a connection held by another machine: %+v %v", views[0].Next, err)
	}
	// Nor is an agent told that the account is not signed in: this machine does not know.
	if list, err := s.Listed(); err != nil || list[0].Next != nil {
		t.Fatalf("listed: %+v %v", list, err)
	}
}

func TestSignInStepSaysTheHubHasNotTakenTheConnection(t *testing.T) {
	h := &lateHub{defaultHub: defaultHub{keys: map[string]string{}, down: true}}
	_, c := qrService(t, h)
	if !c.HubPending || c.Next == nil || !strings.Contains(c.Next.Text.En, "hub") {
		t.Fatalf("pending: %+v next %+v", c, c.Next)
	}
}

// An agent learns that the account is not signed in, without the code itself and without starting a sign-in.
func TestListedNamesTheWaitingSignInWithoutTheCode(t *testing.T) {
	s, c := qrService(t, nil)
	before := qrStarted
	list, err := s.Listed()
	if err != nil || len(list) != 1 || list[0].ID != c.ID || list[0].Next == nil {
		t.Fatalf("listed: %+v %v", list, err)
	}
	if n := list[0].Next; n.Image != "" || n.URL != "" || !strings.Contains(n.Text.En, "Not signed in") || qrStarted != before {
		t.Fatalf("the listing shows more than words or started a sign-in: %+v (%d)", n, qrStarted-before)
	}
}
