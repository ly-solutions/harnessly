// Package buildinfo holds what the linker puts into the hub binary.
package buildinfo

import (
	"os"
	"regexp"
	"runtime/debug"
	"strings"
)

// Version is set at link time: -ldflags "-X github.com/ly-solutions/harnessly/internal/hub/buildinfo.Version=1.2.3".
//
// The hub's image is built for a merge request before its release has a number (the release promotes that very image
// under the semver tag), so the link puts only "dev-<commit>" there. HUB_VERSION, set by the deployment from the
// image's tag, names the release then; a version set at link time wins over it.
var Version = "dev"

var version = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+_-]{0,63}$`)

var Revision string

func init() {
	if linked, ok := strings.CutPrefix(Version, "dev-"); ok {
		Revision = linked
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && Revision == "" {
				Revision = setting.Value
			}
		}
	}
	Version = resolve(Version, os.Getenv("HUB_VERSION"))
}

// CurrentRef accepts the running version or an unambiguous prefix of its build revision.
func CurrentRef(ref string) bool {
	return ref == "" || ref == Version || (len(ref) >= 7 && strings.HasPrefix(Revision, ref))
}

// resolve is the version the hub says: the linked one, unless it is a development build and HUB_VERSION names one.
func resolve(linked, env string) string {
	env = strings.TrimSpace(env)
	if (linked == "dev" || strings.HasPrefix(linked, "dev-")) && version.MatchString(env) {
		return env
	}
	return linked
}
