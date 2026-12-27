// Package gitread reads what a conversation changed in the repositories of this machine and one commit's diff, and
// commits files a person picked. It runs git with bounded time and output.
package gitread

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// field separates the fields of a commit's record in git's output.
const field = "\x1f"

type errBody struct {
	Error   string `json:"error"`
	Message string `json:"message,omitempty"`
}

// Changes is one commit's diff for the changes panel, cut at a file boundary when it is too long.
type Changes struct {
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated"`
}

const maxChangesDiff = 600_000

var shaRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// commitAt is the diff of a commit that must belong to the repository whose top folder is root; false when it does not.
func commitAt(root, sha string) (Changes, bool) {
	if !strings.HasPrefix(root, "/") || strings.Contains(root, "\x00") || !shaRe.MatchString(sha) {
		return Changes{}, false
	}
	r := run{timeout: 15 * time.Second, maxBuffer: 8 * mib}
	top, err := r.git("-C", root, "rev-parse", "--show-toplevel")
	top = jsTrim(top)
	if err != nil || top == "" || resolve(top) != filepath.Clean(root) {
		return Changes{}, false
	}
	kind, err := r.git("-C", root, "cat-file", "-t", sha)
	if err != nil || jsTrim(kind) != "commit" {
		return Changes{}, false
	}
	d, err := r.git("-C", root, "show", "--no-color", "--no-ext-diff", "--format=", sha)
	if err != nil {
		d = ""
	}
	c := Changes{Diff: d, Truncated: jsLength(d) > maxChangesDiff}
	if c.Truncated {
		cut := jsLastIndexOf(d, "\ndiff --git", maxChangesDiff) + 1
		if cut == 0 {
			cut = maxChangesDiff
		}
		c.Diff = jsPrefix(d, cut)
	}
	return c, true
}

// resolve is Node's path.resolve for one path: relative ones against the runtime's folder.
func resolve(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

// CommitChanges answers GET /api/<changes>?root=&sha=: a commit's diff, checked to belong to the repository at root.
// A parameter given more than once counts as missing.
func CommitChanges(q url.Values) (int, any) {
	one := func(k string) string {
		if v := q[k]; len(v) == 1 {
			return v[0]
		}
		return ""
	}
	if c, ok := commitAt(one("root"), one("sha")); ok {
		return 200, c
	}
	return 404, errBody{Error: "Commit not found"}
}
