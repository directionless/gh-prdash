package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionFlag(t *testing.T) {
	for _, arg := range []string{"-version", "--version"} {
		var out, errOut bytes.Buffer
		if code := run([]string{arg}, &out, &errOut); code != 0 {
			t.Errorf("%s: exit %d, %s", arg, code, errOut.String())
		}
		if !strings.HasPrefix(out.String(), name+" dev") {
			t.Errorf("%s: %q", arg, out.String())
		}
	}
	var out, errOut bytes.Buffer
	if code := run([]string{"-h"}, &out, &errOut); code != 0 {
		t.Errorf("-h: exit %d", code)
	}
	if !strings.Contains(errOut.String(), name+" dev") {
		t.Errorf("usage lacks the version:\n%s", errOut.String())
	}
}
