package buildinfo

import (
	"runtime/debug"
	"testing"
)

func info(main string, settings ...string) *debug.BuildInfo {
	bi := &debug.BuildInfo{Main: debug.Module{Version: main}}
	for i := 0; i+1 < len(settings); i += 2 {
		bi.Settings = append(bi.Settings, debug.BuildSetting{Key: settings[i], Value: settings[i+1]})
	}
	return bi
}

func TestResolve(t *testing.T) {
	for _, c := range []struct {
		name             string
		ver, rev         string
		bi               *debug.BuildInfo
		wantVer, wantRev string
	}{
		{"ldflags win", "v1.2.3", "abc", info("v9.9.9", "vcs.revision", "zzz"), "v1.2.3", "abc"},
		{"plain go build in a git checkout", "", "", info("v0.1.1-0.20261130120000-0123456789ab+dirty", "vcs.revision", "0123456789abcdef"),
			"v0.1.1-0.20261130120000-0123456789ab+dirty", "0123456789abcdef"},
		{"go run: no module version", "", "", info("(devel)", "vcs.revision", "fff"), "dev", "fff"},
		{"no build info", "", "", nil, "dev", ""},
	} {
		v, r := resolve(c.ver, c.rev, c.bi)
		if v != c.wantVer || r != c.wantRev {
			t.Errorf("%s: got %q %q, want %q %q", c.name, v, r, c.wantVer, c.wantRev)
		}
	}
}

func TestString(t *testing.T) {
	got := format("x", "v1.2.3", "0123456789abcdef", "go1.27.4")
	if want := "x v1.2.3 (revision 0123456789ab, go1.27.4)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got := format("x", "dev", "", "go1.27.4"); got != "x dev (go1.27.4)" {
		t.Errorf("no revision: %q", got)
	}
}
