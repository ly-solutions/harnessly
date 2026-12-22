package design

import (
	"strings"
	"testing"
)

// A kit of an application's components has no slides to give: a deck pinned to it is not held to its components, and a
// deck without a kit is not asked about it.
func TestAKitWithoutSlideLayoutsDoesNotDrawADeck(t *testing.T) {
	l, _ := strictRig(t, false, false)
	p, err := l.CreateProject("Pitch")
	if err != nil {
		t.Fatal(err)
	}
	if l.StrictOn("x") != "kit" || !strings.Contains(l.KitBrief("x"), "ONLY") || l.KitBrief(p.ID) == "" {
		t.Fatal("a website is held to its kit, or asked which one to take")
	}
	for _, id := range []string{"x", p.ID} {
		if err := l.InitSlides(id, DeckInit{Minutes: 10, Tone: DeckToneTalk}); err != nil {
			t.Fatal(err)
		}
	}
	if on := l.StrictOn("x"); on != "" {
		t.Errorf("slides are held to a kit that has none: %q", on)
	}
	if b := l.KitBrief("x"); strings.Contains(b, "ONLY") || !strings.Contains(b, "design deck x --colors") {
		t.Errorf("brief: %s", b)
	}
	if b := l.KitBrief(p.ID); b != "" {
		t.Errorf("a deck is asked about a kit that cannot draw it: %s", b)
	}
}
