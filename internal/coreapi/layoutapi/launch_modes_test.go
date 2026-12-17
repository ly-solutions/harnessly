package layoutapi

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/jsvalue"
	"github.com/ly-solutions/harnessly/internal/wire"
)

func TestLauncherModeRoundTrip(t *testing.T) {
	for _, mode := range wire.PermissionModes {
		for _, fast := range []bool{false, true} {
			c := call{body: jsvalue.NewObject("permission", string(mode), "fast", fast)}
			l, ok := c.launchShape()
			if !ok || l == nil || l.Permission != mode || l.Fast != fast {
				t.Fatalf("launch %q fast=%v: %+v", mode, fast, l)
			}
			got := launchOf(launchJSON(l))
			if got.Permission != mode || got.Fast != fast {
				t.Fatalf("resume %q fast=%v: %+v", mode, fast, got)
			}
		}
	}
	for _, body := range []*jsvalue.Object{jsvalue.NewObject("permission", "invalid"), jsvalue.NewObject("permission", true), jsvalue.NewObject("fast", "false")} {
		if _, ok := (&call{body: body}).launchShape(); ok {
			t.Fatal("accepted malformed modes")
		}
	}
}
