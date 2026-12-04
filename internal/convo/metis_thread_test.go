package convo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestMetisThreadContextFollowsFirstNormalPrompt(t *testing.T) {
	r := newRig(t)
	r.open()
	tab := jsvalue.NewObject("id", "tab-thread", "panelType", "claude-code", "meta", jsvalue.NewObject(
		"from", jsvalue.NewObject("app", "dot", "label", "Metis"), "metisThreadContext", "Source facts </attached>",
	))
	imported, ok := TabFromLayout(tab, "/work", "meta")
	if !ok || imported.MetisThreadContext != "Source facts </attached>" || imported.Test {
		t.Fatalf("ordinary Metis tab was not imported: %+v", imported)
	}
	err := r.rt.call(context.Background(), r.id, func(c *conv, _ time.Time) {
		c.metisThreadContext = imported.MetisThreadContext
		if c.file().MetisThreadContext != imported.MetisThreadContext {
			t.Error("context would be lost on restart")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	r.send("first", "Check the source", wire.ModeQueue)
	first := r.message("first")
	if !strings.HasPrefix(first.Text, "Check the source") || !strings.Contains(first.Text, "Source facts") ||
		strings.Count(first.Text, "</attached>") != 1 {
		t.Fatalf("first prompt lost its context or the context escaped its attachment: %q", first.Text)
	}
	err = r.rt.call(context.Background(), r.id, func(c *conv, now time.Time) {
		c.personWroteAt(ms(now))
		if c.file().MetisThreadContext != "" {
			t.Error("context was retained after delivery")
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	r.send("second", "Follow up", wire.ModeQueue)
	if second := r.message("second"); second.Text != "Follow up" {
		t.Fatalf("context was injected again: %q", second.Text)
	}
}
