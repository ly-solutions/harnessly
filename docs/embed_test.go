package docs

import (
	"io/fs"
	"os"
	"path"
	"strings"
	"testing"
)

// A page the public export leaves out names the company's hosts and people: it must not travel in a binary either.
func TestGuideHoldsNoInternalPage(t *testing.T) {
	list, err := os.ReadFile("../tools/oss-exclude.txt")
	if err != nil {
		t.Skip("the public tree has no list:", err)
	}
	var out []string
	for line := range strings.Lines(string(list)) {
		if p, ok := strings.CutPrefix(strings.TrimSpace(line), "docs/"); ok {
			out = append(out, p)
		}
	}
	err = fs.WalkDir(Guide, ".", func(p string, _ fs.DirEntry, err error) error {
		for _, x := range out {
			if ok, _ := path.Match(x, p); ok {
				t.Errorf("docs/%s is internal and embedded", p)
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}
