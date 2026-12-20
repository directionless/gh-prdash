package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/persona"
)

func TestRunContainer(t *testing.T) {
	resetHelpCache(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth-secret")
	e := Resolve(nil)[0]
	f := &fakeExec{help: goodHelp, out: "VERDICT: green\n"}
	out, err := e.Run(t.Context(), f.run, Request{Prompt: "review this", Context: persona.ContextRepo, WorkDir: "/tmp/clone"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "VERDICT: green\n" {
		t.Errorf("out = %q", out)
	}
	calls := f.recorded()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want help then run", calls)
	}
	c := calls[1]
	if c.stdin != "review this" {
		t.Errorf("stdin = %q", c.stdin)
	}
	if !slices.Contains(c.env, "CLAUDE_CODE_OAUTH_TOKEN=oauth-secret") {
		t.Errorf("env lacks the token by value")
	}
	if !slices.Contains(c.argv, "/tmp/clone:/work") || !strings.HasPrefix(c.argv[5], "prdash-") || len(c.argv[5]) != len("prdash-")+8 {
		t.Errorf("argv = %q", c.argv)
	}
	for _, a := range c.argv {
		if strings.Contains(a, "oauth-secret") {
			t.Errorf("token value in argv")
		}
	}
}

func TestRunRefusesWithoutToken(t *testing.T) {
	resetHelpCache(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	f := &fakeExec{help: goodHelp}
	_, err := Resolve(nil)[0].Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextDiff})
	if err == nil || !strings.Contains(err.Error(), "claude setup-token") {
		t.Errorf("Run = %v", err)
	}
}

func TestRunFailsCheck(t *testing.T) {
	resetHelpCache(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth-secret")
	f := &fakeExec{help: "Usage: claude\n"}
	_, err := Resolve(nil)[0].Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextDiff})
	if err == nil || !strings.Contains(err.Error(), "--restricted") {
		t.Errorf("Run = %v", err)
	}
	if n := len(f.recorded()); n != 1 {
		t.Errorf("made %d calls, want only the help run", n)
	}
}

// quietLogs drops slog output (the no-sandbox warnings) for the test.
func quietLogs(t *testing.T) {
	t.Helper()
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.DiscardHandler))
	t.Cleanup(func() { slog.SetDefault(prev) })
}

func TestRunNoneUsesTempDir(t *testing.T) {
	resetHelpCache(t)
	quietLogs(t)
	e := Resolve([]config.Engine{{Name: "claude", Sandbox: "none"}})[0]
	f := &fakeExec{help: goodHelp, out: "ok"}
	if _, err := e.Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextDiff}); err != nil {
		t.Fatal(err)
	}
	c := f.recorded()[1]
	if c.dir == "" || c.env != nil {
		t.Errorf("dir = %q env = %q; want a temp dir and inherited env", c.dir, c.env)
	}

	wd := t.TempDir()
	if _, err := e.Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextRepo, WorkDir: wd}); err != nil {
		t.Fatal(err)
	}
	if c := f.recorded()[2]; c.dir != wd {
		t.Errorf("dir = %q, want %q", c.dir, wd)
	}
}

func TestRunRepoNeedsWorkDir(t *testing.T) {
	resetHelpCache(t)
	e := Resolve([]config.Engine{{Name: "claude", Sandbox: "none"}})[0]
	f := &fakeExec{help: goodHelp}
	if _, err := e.Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextRepo}); err == nil {
		t.Error("Run with repo context and no WorkDir succeeded")
	}
}

func TestRunTimeoutStopsContainer(t *testing.T) {
	resetHelpCache(t)
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "oauth-secret")
	e := Resolve(nil)[0]
	f := &fakeExec{help: goodHelp, block: true}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err := e.Run(ctx, f.run, Request{Prompt: "p", Context: persona.ContextDiff})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %v, want DeadlineExceeded", err)
	}
	calls := f.recorded()
	run := calls[len(calls)-2].argv
	stop := calls[len(calls)-1].argv
	if len(stop) != 3 || stop[0] != "container" || stop[1] != "stop" || stop[2] != run[5] || !strings.HasPrefix(stop[2], "prdash-") {
		t.Errorf("last call = %q, want container stop %s", stop, run[5])
	}
	for _, kv := range calls[len(calls)-1].env {
		if !strings.HasPrefix(kv, "PATH=") && !strings.HasPrefix(kv, "HOME=") {
			t.Errorf("stop env has %q; want PATH and HOME only", strings.SplitN(kv, "=", 2)[0])
		}
	}
}

func TestRunScrubsToken(t *testing.T) {
	resetHelpCache(t)
	const tok = "sk-ant-oat01-secretvalue"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", tok)
	e := Resolve(nil)[0]
	var fail bool
	run := func(_ context.Context, argv []string, _ string, _ []string, _ string) (string, error) {
		switch {
		case slices.Contains(argv, "--help"):
			return goodHelp, nil
		case fail:
			return "", errors.New("exit status 1: leaked " + tok)
		}
		return "VERDICT: red\nthe token is " + tok + "\n", nil
	}
	out, err := e.Run(t.Context(), run, Request{Prompt: "p", Context: persona.ContextDiff})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, tok) || !strings.Contains(out, "the token is [redacted]") {
		t.Errorf("out = %q, want the token redacted", out)
	}
	fail = true
	_, err = e.Run(t.Context(), run, Request{Prompt: "p", Context: persona.ContextDiff})
	if err == nil || strings.Contains(err.Error(), tok) || !strings.Contains(err.Error(), "leaked [redacted]") {
		t.Errorf("err = %v, want the token redacted", err)
	}
}

func TestOSExecScrubsBeforeTruncating(t *testing.T) {
	const tok = "sk-ant-oat01-secretvalue-TAILPART"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", tok)
	// The token straddles the truncation point: its last 8 bytes fall inside
	// the kept tail of stderr.
	script := fmt.Sprintf(`printf '%%s%%s' "$TOK" "$(printf 'x%%.0s' $(seq %d))" >&2; exit 1`, maxStderr-8)
	_, err := OSExec(t.Context(), []string{"sh", "-c", script}, "", []string{"TOK=" + tok, "PATH=" + os.Getenv("PATH")}, "")
	if err == nil {
		t.Fatal("want an error")
	}
	if strings.Contains(err.Error(), "TAILPART") || strings.Contains(err.Error(), tok) {
		t.Errorf("token tail leaked: %q", err.Error()[:80])
	}
}

func TestOSExec(t *testing.T) {
	out, err := OSExec(t.Context(), []string{"cat"}, t.TempDir(), nil, "hello")
	if err != nil || out != "hello" {
		t.Errorf("OSExec cat = %q, %v", out, err)
	}
	_, err = OSExec(t.Context(), []string{"sh", "-c", "echo oops >&2; exit 3"}, "", nil, "")
	if err == nil || !strings.Contains(err.Error(), "oops") {
		t.Errorf("OSExec failing = %v, want stderr in the error", err)
	}
}

func TestOSExecStdoutWhenNoStderr(t *testing.T) {
	_, err := OSExec(t.Context(), []string{"sh", "-c", "echo usage limit reached; exit 1"}, "", nil, "")
	if err == nil || !strings.Contains(err.Error(), "usage limit reached") {
		t.Errorf("OSExec = %v, want stdout in the error when stderr is empty", err)
	}
}

func TestOSTermExecCancelSendsSIGTERM(t *testing.T) {
	ready := t.TempDir() + "/ready"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for i := 0; i < 500; i++ {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	script := `trap 'kill $p; exit 7' TERM; sleep 5 & p=$!; : > "$READY"; wait`
	err := OSTermExec(ctx, []string{"sh", "-c", script}, append(os.Environ(), "READY="+ready))
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Fatalf("err = %v, want exit status 7 (SIGTERM caught)", err)
	}
}
