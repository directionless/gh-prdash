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
	if code := run([]string{"serve", "-config", "/nonexistent/config.json"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "config.example.json") {
		t.Errorf("stderr lacks the example hint:\n%s", errOut.String())
	}
}

func TestNoArgsAndHelp(t *testing.T) {
	for _, args := range [][]string{nil, {"help"}} {
		var out, errOut bytes.Buffer
		if code := run(args, &out, &errOut); code != 0 {
			t.Fatalf("%v: exit %d", args, code)
		}
		for _, w := range []string{name + " dev", "serve", "review", "interactive"} {
			if !strings.Contains(out.String(), w) {
				t.Errorf("%v: help lacks %q:\n%s", args, w, out.String())
			}
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
	if !strings.Contains(errOut.String(), "bogus") || !strings.Contains(errOut.String(), "review") {
		t.Errorf("stderr:\n%s", errOut.String())
	}
}

func TestServeRejectsOldFlagPlacement(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"serve", "-bogus"}, &out, &errOut); code != 2 {
		t.Fatalf("exit %d, want 2", code)
	}
}

func TestReviewUsage(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"review"}, &out, &errOut); code != 2 {
		t.Fatalf("no PR: exit %d, want 2", code)
	}
}

func TestReviewChecksEveryTargetFirst(t *testing.T) {
	cfg := writeConfig(t, `{"repos":[{"repo":"o/r"}],"store":{"url":"unused"}}`)
	var out, errOut bytes.Buffer
	if code := run([]string{"review", "-config", cfg, "1", "other/repo#2"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1; %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "other/repo on github.com is not a configured repo") {
		t.Errorf("stderr:\n%s", errOut.String())
	}
}

func TestReviewNeedsStore(t *testing.T) {
	cfg := writeConfig(t, `{"repos":[{"repo":"o/r"}]}`)
	var out, errOut bytes.Buffer
	if code := run([]string{"review", "-config", cfg, "1"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1; %s", code, errOut.String())
	}
	if !strings.Contains(errOut.String(), "store.url") {
		t.Errorf("stderr:\n%s", errOut.String())
	}
}

func TestReviewNoPersonas(t *testing.T) {
	dir := t.TempDir()
	cfg := writeConfig(t, `{"repos":[{"repo":"o/r"}],"store":{"url":"unused"},"personas_dir":"`+dir+`"}`)
	var out, errOut bytes.Buffer
	if code := run([]string{"review", "-config", cfg, "1"}, &out, &errOut); code != 1 {
		t.Fatalf("exit %d, want 1; %s", code, errOut.String())
	}
	if want := "no personas in " + dir + " (copy personas.example/ there)"; !strings.Contains(errOut.String(), want) {
		t.Errorf("stderr lacks %q:\n%s", want, errOut.String())
	}
}

func TestStringList(t *testing.T) {
	var l stringList
	for _, v := range []string{"a", "b"} {
		if err := l.Set(v); err != nil {
			t.Fatal(err)
		}
	}
	if len(l) != 2 || l[0] != "a" || l[1] != "b" || l.String() != "a,b" {
		t.Errorf("got %v", l)
	}
}
