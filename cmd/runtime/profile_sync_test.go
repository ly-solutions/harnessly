package main

import (
	"os"
	"testing"
)

func TestProfileSwitchIsMachineLocal(t *testing.T) {
	t.Setenv("RUNTIME_PROFILE_SYNC", "off")
	a, b := t.TempDir(), t.TempDir()
	if err := profileItem(a).Set("on"); err != nil {
		t.Fatal(err)
	}
	if profileMode(a) {
		t.Fatal("overrode deployment policy")
	}
	if err := os.Unsetenv("RUNTIME_PROFILE_SYNC"); err != nil {
		t.Fatal(err)
	}
	if !profileMode(a) || profileMode(b) {
		t.Fatal("unexpected profile state")
	}
	if err := profileItem(a).Set("off"); err != nil || profileMode(a) {
		t.Fatal("still on")
	}
}
