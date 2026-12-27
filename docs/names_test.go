package docs

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The programs' texts and comments send people to pages of docs/: a page that moved takes its mentions with it.
func TestPagesNamedInTheSourceExist(t *testing.T) {
	named := regexp.MustCompile(`(?:^|[\s("'` + "`" + `«])(docs/[A-Za-z0-9_./-]+\.md)`)
	root := ".."
	check := func(path string) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for n, line := range bytes.Split(src, []byte("\n")) {
			for _, m := range named.FindAllSubmatch(line, -1) {
				if _, err := os.Stat(filepath.Join(root, string(m[1]))); err != nil {
					t.Errorf("%s:%d names %s, which is not there", path, n+1, m[1])
				}
			}
		}
	}
	for _, dir := range []string{"cmd", "internal", "tools", "deploy"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if n := d.Name(); n == "testdata" || n == "vendor" || n == "node_modules" || strings.HasSuffix(n, "fake") {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
				check(path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"install.sh", "Dockerfile"} {
		check(filepath.Join(root, f))
	}
}
