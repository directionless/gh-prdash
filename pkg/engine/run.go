package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/directionless/gh-prdash/pkg/persona"
)

// Request is one review run.
type Request struct {
	Prompt  string
	Context persona.Context
	WorkDir string // throwaway clone for repo context; "" for diff
	Broker  Broker // when set, containers get placeholders instead of tokens
}

// Exec is how commands run; tests replace it. A nil env inherits the
// parent's environment.
type Exec func(ctx context.Context, argv []string, dir string, env []string, stdin string) (stdout string, err error)

const (
	stopTimeout = 10 * time.Second
	maxStderr   = 2048
	// minRedact is the shortest token value scrubbed from output; shorter
	// values would redact ordinary text and can't be real tokens anyway.
	minRedact = 8
	redacted  = "[redacted]"
)

// Run runs the engine on req and returns its stdout. Claude engines pass the
// safety check first. The timeout is the caller's (on ctx); when ctx ends,
// the container is stopped. The sign-in token's value is scrubbed from the
// output and the error.
func (e Engine) Run(ctx context.Context, run Exec, req Request) (string, error) {
	out, err := e.runOnce(ctx, run, req)
	out = scrub(out)
	if err != nil {
		if msg := scrub(err.Error()); msg != err.Error() {
			// A fresh error: wrapping would keep the token reachable via Unwrap.
			err = errors.New(msg)
		}
	}
	return out, err
}

// scrub replaces the sign-in tokens' values in s: claude's, and codex's
// seen this run. Values too short to be tokens are left alone.
func scrub(s string) string {
	for _, tok := range append([]string{os.Getenv(tokenVar)}, codexSecretValues()...) {
		if len(tok) >= minRedact {
			s = strings.ReplaceAll(s, tok, redacted)
		}
	}
	return s
}

func (e Engine) runOnce(ctx context.Context, run Exec, req Request) (string, error) {
	if req.Context == persona.ContextRepo && req.WorkDir == "" {
		return "", fmt.Errorf("engine %q: repo context needs a work dir", e.Name)
	}
	if err := e.Check(ctx, run); err != nil {
		return "", err
	}
	env, err := e.Env(os.Getenv)
	if err != nil {
		return "", fmt.Errorf("engine %q: %w", e.Name, err)
	}
	var l launch
	if e.Sandbox == SandboxContainer {
		var cleanup func()
		if env, l, cleanup, err = e.containerSetup(ctx, run, req.Broker, env); err != nil {
			return "", fmt.Errorf("engine %q: %w", e.Name, err)
		}
		defer cleanup()
	}
	name, err := containerName()
	if err != nil {
		return "", err
	}
	argv := e.launchArgv(req.Context, req.WorkDir, name, l)

	dir := ""
	if e.Sandbox != SandboxContainer {
		slog.Warn("engine runs on the host without a container sandbox", "engine", e.Name)
		if e.IsClaude() && os.Getenv("ANTHROPIC_API_KEY") != "" {
			slog.Warn("ANTHROPIC_API_KEY is set: claude -p bills it instead of the subscription", "engine", e.Name)
		}
		dir = req.WorkDir
		if req.Context != persona.ContextRepo {
			tmp, err := os.MkdirTemp("", "prdash-engine-")
			if err != nil {
				return "", fmt.Errorf("engine %q: %w", e.Name, err)
			}
			defer os.RemoveAll(tmp)
			dir = tmp
		}
	}

	out, err := run(ctx, argv, dir, env, req.Prompt)
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		if e.Sandbox == SandboxContainer {
			e.stop(ctx, run, name)
		}
		return "", fmt.Errorf("engine %q: %w", e.Name, ctx.Err())
	}
	return "", fmt.Errorf("engine %q: %w", e.Name, err)
}

// TermExec runs argv with env, stdio wired to the terminal.
type TermExec func(ctx context.Context, argv, env []string) error

// OSTermExec is the real TermExec.
func OSTermExec(ctx context.Context, argv, env []string) error {
	if len(argv) == 0 {
		return errors.New("exec: empty argv")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // argv is built and checked by RunInteractive
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	// SIGTERM, not the default SIGKILL, so the runtime CLI can restore the
	// terminal; WaitDelay kills it if it doesn't exit.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = stopTimeout
	return cmd.Run()
}

// stop stops the container, best effort, on a fresh short context. The
// runtime gets PATH and HOME only: stopping needs no token.
func (e Engine) stop(ctx context.Context, run Exec, name string) {
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopTimeout)
	defer cancel()
	if _, err := run(sctx, []string{e.Runtime, "stop", name}, "", baseEnv(os.Getenv), ""); err != nil {
		slog.Warn("stopping engine container failed", "engine", e.Name, "container", name, "err", err)
	}
}

// containerName is prdash-<8 random hex>.
func containerName() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("container name: %w", err)
	}
	return "prdash-" + hex.EncodeToString(b), nil
}

// OSExec is the real Exec. Stderr (or stdout, when stderr is empty) is in the error on failure, scrubbed of the
// token and then truncated: truncating first could cut a token in two and
// leave its tail unredacted.
func OSExec(ctx context.Context, argv []string, dir string, env []string, stdin string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("exec: empty argv")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // argv is built from the engine config, which the user wrote
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(stdin)
	cmd.WaitDelay = stopTimeout
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// Some failures (claude -p's usage limit among them) are reported on
		// stdout, so use that when stderr is empty.
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		msg = scrub(msg)
		if len(msg) > maxStderr {
			msg = "..." + msg[len(msg)-maxStderr:]
		}
		return "", fmt.Errorf("%s: %w: %s", argv[0], err, msg)
	}
	return stdout.String(), nil
}
