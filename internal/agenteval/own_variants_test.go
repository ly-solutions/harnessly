package agenteval

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The scenario files of the own-message variants are the table, rendered. HRN_UPDATE_VARIANTS=1 writes them.
func TestOwnVariantsAreInSync(t *testing.T) {
	dir := filepath.Join("..", "..", "evals", "agent")
	files := OwnVariantFiles()
	if len(files) < 125 {
		t.Fatalf("the table holds %d variants", len(files))
	}
	for name, want := range files {
		path := filepath.Join(dir, name)
		if os.Getenv("HRN_UPDATE_VARIANTS") == "1" {
			if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s differs from the table: HRN_UPDATE_VARIANTS=1 go test ./internal/agenteval -run OwnVariants", name)
		}
	}
}

// Every kind has its twenty or more, each with a check, and the cases that must not react are in too.
func TestOwnVariantsCoverTheKinds(t *testing.T) {
	per := map[string]int{}
	closes, keeps := 0, 0
	for _, v := range OwnVariants() {
		per[v.Kind]++
		if v.Kind == "close" {
			if v.Closes {
				closes++
			} else {
				keeps++
			}
		}
		if !strings.Contains(RenderOwnVariant(v), "expect:") {
			t.Errorf("%s has no check", OwnVariantFile(v))
		}
	}
	for _, kind := range []string{"promise", "question", "fact", "close", "noise"} {
		if per[kind] < 25 {
			t.Errorf("%s: %d variants", kind, per[kind])
		}
	}
	if closes < 5 || keeps < 5 {
		t.Errorf("close: %d closing, %d staying open", closes, keeps)
	}
}
