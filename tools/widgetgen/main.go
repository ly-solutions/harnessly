// widgetgen writes the Go and TypeScript types of the widget catalog from its registry
// (internal/widgetcatalog/registry and primitives.json) and the gallery of states. Run from the repository root: go run ./tools/widgetgen
package main

import (
	"fmt"
	"os"

	"github.com/ly-solutions/harnessly/internal/widgetcatalog"
)

func main() {
	files, err := widgetcatalog.Generated(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "widgetgen:", err)
		os.Exit(1)
	}
	for path, data := range files {
		if err := os.WriteFile(path, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, "widgetgen:", err)
			os.Exit(1)
		}
	}
}
