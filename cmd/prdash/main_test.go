package main

import (
	"bytes"
	"os"
	"path/filepath"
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

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckConfig(t *testing.T) {
	good := writeConfig(t, `{"repos":[{"repo":"o/r"}]}`)
	var out, errOut bytes.Buffer
	if code := run([]string{"-config", good, "-check-config"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d, %s", code, errOut.String())
	}
	if strings.TrimSpace(out.String()) != "config ok" {
		t.Errorf("stdout %q", out.String())
	}

	bad := writeConfig(t, `{"repos":[{"repo":"nonsense"}]}`)
	out.Reset()
	errOut.Reset()
	if code := run([]string{"-config", bad, "-check-config"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "nonsense") {
		t.Errorf("stderr does not name the problem:\n%s", errOut.String())
	}
}

func TestMissingConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"-config", "/nonexistent/config.json"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "config.example.json") {
		t.Errorf("stderr lacks the example hint:\n%s", errOut.String())
	}
}
