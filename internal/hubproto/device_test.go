package hubproto

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// TestDeviceDialFromTheShell checks a dial header the desktop app made (native/src/device_link.rs, dial_header with the
// seed [3; 32], device dv_1, t 1700000000, nonce [9; 16]): the two sides sign and check the same message.
func TestDeviceDialFromTheShell(t *testing.T) {
	const header = "Harnessly-Ed25519 m=dv_1, t=1700000000, n=CQkJCQkJCQkJCQkJCQkJCQ, " +
		"s=BOYGSbsX3MkxX2ulqOGEdzZWIv1hsSyOca41kwowG7aiFUfoj1hiGXkScEBntl0J1_iMjn_tdQv-vUuj5EHlAg"
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, ed25519.SeedSize))
	pub := priv.Public().(ed25519.PublicKey)
	if got := base64.StdEncoding.EncodeToString(pub); got != "7UkoxijRwsbq6QM4kFmVYSlZJzpcY/k2NsFGFKyHN9E=" {
		t.Fatalf("public key %s differs from the shell's", got)
	}
	a, err := ParseDialHeader(header)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1700000000, 0)
	if err := VerifyDeviceDial(pub, a, "hub.example.com", now); err != nil {
		t.Fatalf("the shell's dial does not verify: %v", err)
	}
	if err := VerifyDeviceDial(pub, a, "other.example.com", now); err == nil {
		t.Fatal("a dial for another host verified")
	}
	if err := VerifyDial(pub, a, "hub.example.com", now); err == nil {
		t.Fatal("a device's dial verified as a machine's")
	}
	// Ours signs what the shell checks the same way.
	h, err := SignDeviceDial(priv, "dv_1", now, "hub.example.com")
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseDialHeader(h)
	if err != nil || VerifyDeviceDial(pub, b, "hub.example.com", now) != nil {
		t.Fatalf("own dial: %v", err)
	}
}

// The computer_* contract of Harnessly Desktop: observing needs the screen, acting needs input; the old tools of
// Freefall and of the Mac agent's executor are not let through.
func TestComputerToolsGrants(t *testing.T) {
	for _, name := range []string{"computer_list_apps", "computer_snapshot", "computer_act_status", "computer_cancel", "computer_release"} {
		if got := DeviceMCPGrant(name); got != GrantScreen || !AnyOSDeviceTool(name) {
			t.Fatalf("%s: grant %q", name, got)
		}
	}
	for _, name := range []string{"computer_act", "computer_act_append", "computer_click", "computer_type", "computer_acquire"} {
		if got := DeviceMCPGrant(name); got != GrantInput || !AnyOSDeviceTool(name) {
			t.Fatalf("%s: grant %q", name, got)
		}
	}
	for _, name := range []string{"computer_task", "computer_task_status", "computer_observe", "computer_stop", "computer_batch", "computer_drive"} {
		if got := DeviceMCPGrant(name); got != "" || AnyOSDeviceTool(name) {
			t.Fatalf("%s: grant %q", name, got)
		}
	}
	if AnyOSDeviceTool("chrome_open") || AnyOSDeviceTool("files_read") {
		t.Fatal("the Mac's own tools are not any-OS")
	}
}

func TestInputGrant(t *testing.T) {
	g := DeviceGrants{Screen: true, Input: true}
	if !g.Has(GrantInput) || g.Without([]string{GrantInput}).Input || !slices.Contains(g.Names(), GrantInput) {
		t.Fatalf("input grant: %+v", g)
	}
	if !slices.Contains(AllGrants, GrantInput) {
		t.Fatal("input is not a known right")
	}
}

// approval_id leaves the arguments for _meta: the device checks the approved call without it.
func TestComputerApprovalID(t *testing.T) {
	args, id := ComputerApprovalID(json.RawMessage(`{"state_id":"st_1","approval_id":"0f3c5a1e-1111-4222-8333-444455556666"}`))
	if id != "0f3c5a1e-1111-4222-8333-444455556666" || string(args) != `{"state_id":"st_1"}` {
		t.Fatalf("got %s %q", args, id)
	}
	args, id = ComputerApprovalID(json.RawMessage(`{"state_id":"st_1"}`))
	if id != "" || string(args) != `{"state_id":"st_1"}` {
		t.Fatalf("got %s %q", args, id)
	}
}
