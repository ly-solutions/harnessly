package main

import (
	"testing"

	"github.com/ly-solutions/harnessly/internal/gate"
)

func TestGoldenChangesRoute(t *testing.T) {
	replayGolden(t, "testdata/changes-golden.json", func(f *gate.Gate, d deps) {
		f.Add(f.AsRoutes(changesRoutes(d)...)...)
		f.Add(f.AsRoutes(gitRoutes(d)...)...)
	})
}
