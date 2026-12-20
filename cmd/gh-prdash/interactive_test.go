package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func stubTerminal(t *testing.T, v bool) {
	t.Helper()
	old := isTerminal
	isTerminal = func(*os.File) bool { return v }
	t.Cleanup(func() { isTerminal = old })
}

func runInteractiveArgs(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(append([]string{"interactive"}, args...), &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestInteractiveUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"o/r#1", "o/r#2"}} {
		code, _, stderr := runInteractiveArgs(args...)
		if code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
		if !strings.Contains(stderr, "Usage:") {
			t.Errorf("%v: no usage:\n%s", args, stderr)
		}
	}
}

func TestInteractiveNeedsTerminal(t *testing.T) {
	stubTerminal(t, false)
	code, _, stderr := runInteractiveArgs("-config", "/nonexistent/config.json", "o/r#1")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr, "needs a terminal") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestInteractiveNeedsStore(t *testing.T) {
	stubTerminal(t, true)
	cfg := writeConfig(t, `{"repos":[{"repo":"o/r"}]}`)
	code, _, stderr := runInteractiveArgs("-config", cfg, "o/r#1")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr, "store.url") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestInteractiveUnknownHarness(t *testing.T) {
	stubTerminal(t, true)
	cfg := writeConfig(t, `{"repos":[{"repo":"o/r"}],"store":{"url":"ssh://git@example/x.git"}}`)
	code, _, stderr := runInteractiveArgs("-config", cfg, "-harness", "codex", "o/r#1")
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr, `"name": "codex"`) {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestHeldWriter(t *testing.T) {
	var out bytes.Buffer
	h := &heldWriter{w: &out}
	_, _ = h.Write([]byte("a\n"))
	h.hold()
	_, _ = h.Write([]byte("b\n"))
	if out.String() != "a\n" {
		t.Fatalf("while held, out = %q", out.String())
	}
	h.release()
	_, _ = h.Write([]byte("c\n"))
	if out.String() != "a\nb\nc\n" {
		t.Errorf("out = %q", out.String())
	}
}
