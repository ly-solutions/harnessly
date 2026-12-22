package design

import (
	"strings"
	"testing"
)

func TestTheDeckBriefIsTheSlidesOne(t *testing.T) {
	l, id := newSlides(t)
	text := l.ContinueInstructions(l.ReadArtifact(id))
	if !strings.Contains(text, "design layouts deck") || strings.Contains(text, "design guide mobile") {
		t.Errorf("a deck is told to work like a screen: %s", text)
	}
	site, err := l.CreateProject("Site")
	if err != nil {
		t.Fatal(err)
	}
	if text := l.ContinueInstructions(l.ReadArtifact(site.ID)); strings.Contains(text, "design layouts deck") || !strings.Contains(text, "design guide mobile") {
		t.Errorf("a website is told to work like a deck: %s", text)
	}
	en, _ := WorkGuide("slides", "acme")
	if strings.Contains(en, "{{") || strings.Count(en, "\n1. ")+strings.Count(en, "\n7. ") != 2 {
		t.Errorf("slides brief: %s", en)
	}
}
