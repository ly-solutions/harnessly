package machines

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotIncludesAntigravityLimitsWhenPresentAndOmitsWhenAbsent(t *testing.T) {
	dir := t.TempDir()
	snap := NewSnapshot(SnapshotConfig{DataDir: dir})
	now := float64(1796244000)

	// Absent: JSON omits the "antigravity" field (preserving existing golden shape).
	empty := snap.Limits(now)
	if empty.Antigravity != nil {
		t.Fatalf("expected nil Antigravity, got %+v", empty.Antigravity)
	}
	rawEmpty, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	var mEmpty map[string]any
	if err := json.Unmarshal(rawEmpty, &mEmpty); err != nil {
		t.Fatal(err)
	}
	if _, has := mEmpty["antigravity"]; has {
		t.Fatalf("expected antigravity omitted when nil: %s", rawEmpty)
	}

	// Present: parsed into MachineLimits.Antigravity with fiveHour and sevenDay windows.
	rateLimits := `{"antigravity":{"ts":1796244000,"source":"antigravity-usage","extra":[{"id":"3p-5h","title":"Claude","kind":"five_hour","window":{"used_percentage":0,"resets_at":1796262000,"reset_unknown":true}}],"five_hour":{"used_percentage":11,"resets_at":1796250000,"at":1796244000},"seven_day":{"used_percentage":15,"resets_at":1796800000,"at":1796244000}}}`
	if err := os.WriteFile(filepath.Join(dir, "rate-limits.json"), []byte(rateLimits), 0o600); err != nil {
		t.Fatal(err)
	}
	got := snap.Limits(now)
	if got.Antigravity == nil || got.Antigravity.FiveHour == nil || got.Antigravity.SevenDay == nil {
		t.Fatalf("expected antigravity windows, got %+v", got.Antigravity)
	}
	if len(got.Antigravity.Extra) != 1 || got.Antigravity.Extra[0].Kind != "five_hour" || !got.Antigravity.Extra[0].ResetUnknown {
		t.Fatalf("missing Claude quota: %+v", got.Antigravity.Extra)
	}
	if float64(got.Antigravity.FiveHour.UsedPct) != 11 || float64(got.Antigravity.SevenDay.UsedPct) != 15 {
		t.Fatalf("unexpected percentages: 5h=%v 7d=%v", got.Antigravity.FiveHour.UsedPct, got.Antigravity.SevenDay.UsedPct)
	}
}
