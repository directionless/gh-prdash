// Package buildinfo settles the binary's version and git revision, before
// anything reads them. The Makefile sets both with -ldflags from git
// (VERSION = git describe). Without the Makefile, a plain `go build` in a git
// checkout still gets a version from Go's own VCS stamping; `go run` and test
// binaries get "dev".
//
// The values live in github.com/prometheus/common/version, which the
// Makefile's -ldflags set, so -version and the build agree. Importing this
// package is enough to settle them.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"

	"github.com/prometheus/common/version"
)

func init() {
	bi, _ := debug.ReadBuildInfo()
	version.Version, version.Revision = resolve(version.Version, version.Revision, bi)
}

// resolve picks the version and revision: from -ldflags if set, else from
// Go's build info, else "dev" and no revision.
func resolve(ver, rev string, bi *debug.BuildInfo) (string, string) {
	if bi != nil {
		if ver == "" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			ver = bi.Main.Version
		}
		if rev == "" {
			for _, s := range bi.Settings {
				if s.Key == "vcs.revision" {
					rev = s.Value
				}
			}
		}
	}
	if ver == "" {
		ver = "dev"
	}
	return ver, rev
}

// String is the one-line version, as -version prints it and usage shows it:
// "prdash v1.2.3 (revision 0123456789ab, go1.27.4)".
func String(name string) string {
	return format(name, version.Version, version.Revision, runtime.Version())
}

func format(name, ver, rev, goVer string) string {
	if rev == "" {
		return fmt.Sprintf("%s %s (%s)", name, ver, goVer)
	}
	if len(rev) > 12 {
		rev = rev[:12]
	}
	return fmt.Sprintf("%s %s (revision %s, %s)", name, ver, rev, goVer)
}
