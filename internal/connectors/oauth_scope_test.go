package connectors

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ly-solutions/harnessly/internal/hubproto"
)

func TestOAuthSpoolScope(t *testing.T) {
	m := &Managed{dir: t.TempDir()}
	rep := hubproto.OAuthReply{Connection: "../other", Lease: 4, Status: 200}
	if m.spoolWrite(rep) == nil {
		t.Fatal("accepted invalid connection ID")
	}
	rep.Connection = "cx-test"
	if err := m.spoolWrite(rep); err != nil {
		t.Fatal(err)
	}
	if got := m.spoolLocked(); len(got) != 1 || got[0].Connection != rep.Connection {
		t.Fatal("reply not recovered")
	}
	if err := os.WriteFile(filepath.Join(m.spoolDir(), "key"), []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if m.spoolWrite(rep) == nil {
		t.Fatal("replaced a damaged spool key")
	}
	if _, err := os.Stat(filepath.Join(m.spoolDir(), "cx-test-4.spool")); err != nil {
		t.Fatal("lost original sealed reply")
	}
}
