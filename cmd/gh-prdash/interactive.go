package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/directionless/gh-prdash/pkg/buildinfo"
	"github.com/directionless/gh-prdash/pkg/engine"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/interactive"
	"github.com/directionless/gh-prdash/pkg/review"
)

// isTerminal reports whether f is a character device. Tests replace it.
var isTerminal = func(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

func runInteractive(args []string, stdin *os.File, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(name+" interactive", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", configUsage)
	harness := fs.String("harness", "claude", "engine to run: claude, or codex (add {\"name\": \"codex\"} to engines)")
	model := fs.String("model", "", "model (default: the engine's model, else opus for claude)")
	base := fs.Bool("base", false, "start on the PR's base branch instead of its head")
	debug := fs.Bool("debug", false, "log every request the token proxy forwards (method, path and status; never headers), keep the temp directory, and keep codex's own log")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "%s\n\nUsage: %s interactive [flags] <PR>\n\n<PR> is a PR URL, owner/repo#N, or N (with exactly one configured repo).\nThe session runs in a container on a throwaway clone; commits are exported as patches.\n\n", buildinfo.String(name), name)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}

	logs := &heldWriter{w: stderr}
	logger := newLogger(logs, *debug)
	slog.SetDefault(logger)
	if !isTerminal(stdin) || !isTerminal(os.Stdout) {
		logger.Error("interactive needs a terminal on stdin and stdout (under op run, add --no-masking: masking pipes the output)")
		return 1
	}
	if err := interactiveSession(*configPath, fs.Arg(0), *harness, *model, *base, *debug, stdout, stderr, logger, logs); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func interactiveSession(configPath, target, harness, model string, base, debug bool, stdout, stderr io.Writer, logger *slog.Logger, logs *heldWriter) error {
	cfg, ok := loadConfig(configPath, logger)
	if !ok {
		return errors.New("cannot continue without a config")
	}
	if cfg.StoreURL == "" {
		return errors.New("interactive sessions need a store: set store.url in the config")
	}
	key, err := review.ParseTarget(target, cfg.Repos)
	if err != nil {
		return err
	}
	var eng engine.Engine
	found := false
	for _, e := range engine.Resolve(cfg.Engines) {
		if e.Name == harness {
			eng, found = e, true
			break
		}
	}
	if !found {
		if harness == "codex" {
			return errors.New(`no codex engine: add {"name": "codex"} to "engines" in the config`)
		}
		return fmt.Errorf("no engine named %q (use claude or codex)", harness)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := eng.CheckInteractive(ctx, engine.OSExec); err != nil {
		return err
	}
	token, err := tokenFromEnv(ctx)
	if err != nil {
		return err
	}
	storeDir, err := gitx.DefaultStoreDir()
	if err != nil {
		return err
	}
	repos, err := gitx.DefaultRepoCache()
	if err != nil {
		return err
	}
	client := github.NewClient("https://api.github.com/graphql", token, &http.Client{Timeout: 60 * time.Second})

	var br engine.Broker
	if cfg.TokenProxy {
		b, err := startBroker(ctx, []engine.Engine{eng})
		if err != nil {
			return err
		}
		if b != nil {
			defer func() { _ = b.Close() }()
			br = b
		}
	}

	d := interactive.Deps{
		FetchPR: client.FetchPR,
		Repos:   repos,
		Store:   &gitx.Store{Dir: storeDir, URL: cfg.StoreURL},
		Git:     gitx.Run,
		Session: func(ctx context.Context, s engine.Session) error {
			// The harness gets Ctrl-C through the terminal; the host must
			// not take the container down with it.
			signal.Ignore(os.Interrupt)
			defer signal.Reset(os.Interrupt)
			// Log lines written while the harness owns the screen would
			// land in the middle of its UI; hold them until it exits.
			logs.hold()
			defer logs.release()
			return eng.RunInteractive(ctx, engine.OSExec, engine.OSTermExec, s)
		},
		Out:  stdout,
		Warn: stderr,
	}
	_, err = interactive.Run(ctx, d, key, interactive.Options{
		Model:  eng.InteractiveModel(model),
		Base:   base,
		Broker: br,
		Debug:  debug,
	})
	return err
}

// heldWriter passes writes through, except between hold and release, when
// it keeps them and writes them out at release. Log lines go through it so
// that none land on the screen while a harness is drawing there.
type heldWriter struct {
	mu   sync.Mutex
	w    io.Writer
	held *bytes.Buffer // non-nil while holding
}

func (h *heldWriter) Write(p []byte) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held != nil {
		return h.held.Write(p)
	}
	return h.w.Write(p)
}

func (h *heldWriter) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == nil {
		h.held = &bytes.Buffer{}
	}
}

func (h *heldWriter) release() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held != nil {
		_, _ = h.w.Write(h.held.Bytes())
		h.held = nil
	}
}
