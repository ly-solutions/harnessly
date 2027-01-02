package transcript

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func codexRestoreFixture(t testing.TB) (string, int64) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "history.jsonl")
	var b strings.Builder
	text := strings.Repeat("сообщение ", 32)
	for i := range 1600 {
		fmt.Fprintf(&b, `{"timestamp":"2026-03-01T10:00:00.000Z","type":"event_msg","payload":{"type":"agent_message","message":"%s %d"}}`+"\n", text, i)
	}
	b.WriteString("malformed\n")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return p, int64(b.Len())
}

func TestCodexFullReadKeepsWindowBoundaries(t *testing.T) {
	file, n := codexRestoreFixture(t)
	for _, test := range [][2]int64{{n, -1}, {n / 2, n / 2}, {n / 2, n/2 + 4010}, {n / 2, -1}, {n * 2, -1}, {n / 2, n / 4}, {0, -1}} {
		full := ReadCodexBefore(file, test[0], math.MaxInt32, test[1], codexOpts())
		// Just below the all-entries marker takes the normal window search.
		window := ReadCodexBefore(file, test[0], math.MaxInt32-1, test[1], codexOpts())
		if !reflect.DeepEqual(full, window) {
			t.Fatalf("changed result before %d through %d, entries %d vs %d", test[0], test[1], len(full.Entries), len(window.Entries))
		}
	}
}

func BenchmarkCodexReleasedFeed(b *testing.B) {
	file, n := codexRestoreFixture(b)
	for _, tc := range []struct {
		name  string
		limit int
	}{{"window-search", math.MaxInt32 - 1}, {"all", math.MaxInt32}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				page := ReadCodexBefore(file, n, tc.limit, -1, CodexOptions{})
				if len(page.Entries) != 1600 {
					b.Fatalf("got %d entries", len(page.Entries))
				}
			}
		})
	}
}
