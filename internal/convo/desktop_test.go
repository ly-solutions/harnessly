package convo

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ly-solutions/harnessly/internal/wire"
)

type desktopMarks struct {
	mu    sync.Mutex
	marks []string
}

func (d *desktopMarks) mark(session string, o *wire.DesktopOrigin) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if o == nil {
		d.marks = append(d.marks, session+"=-")
		return
	}
	d.marks = append(d.marks, session+"="+o.Device)
}

func (d *desktopMarks) got() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return strings.Join(d.marks, " ")
}

// The person's prompt from Harnessly Desktop marks the chat's session with the device and leaves the words as they are;
// one from another device takes the mark away; another agent's message says nothing of where the person is.
func TestSendMarksTheDesktopAside(t *testing.T) {
	marks := &desktopMarks{}
	r := newRig(t)
	r.rt = NewInline(Deps{MachineID: "m1", Publisher: r.pub, Machine: r.machine, Launcher: r.launcher, Clock: r.clock,
		Store: NewStore(filepath.Join(r.dir, "v2")), Limits: wire.DefaultLimits, DesktopMark: marks.mark})
	r.open()
	session := r.record().Session
	if session == "" {
		t.Skip("the rig's chat has no session")
	}
	send := func(id string, d *wire.DesktopOrigin) {
		t.Helper()
		res := r.do(wire.SendCmd{OpID: id, ClientID: id, ConversationID: r.id, Text: "open the dashboard",
			Mode: wire.ModeQueue, Kind: wire.KindPrompt, AttachmentIDs: []string{}, Desktop: d})
		if res.R != wire.ResultQueued && res.R != wire.ResultAccepted {
			t.Fatalf("send %s: %+v", id, res)
		}
	}
	send("m1", &wire.DesktopOrigin{Device: "dv_example1"})
	if m := r.message("m1"); m.Text != "open the dashboard" {
		t.Fatalf("text: %q", m.Text)
	}
	send("m2", nil)
	peer := PeerClientPrefix + "x1"
	_ = r.do(wire.SendCmd{OpID: peer, ClientID: peer, ConversationID: r.id, Text: "from another agent",
		Mode: wire.ModeQueue, Kind: wire.KindPrompt, AttachmentIDs: []string{}})
	if want := session + "=dv_example1 " + session + "=-"; marks.got() != want {
		t.Fatalf("marks %q, want %q", marks.got(), want)
	}
}
