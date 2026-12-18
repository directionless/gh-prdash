// Command prdash serves a local dashboard of GitHub pull request review state.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"github.com/directionless/osquery-review-dashboard/pkg/buildinfo"
	"github.com/directionless/osquery-review-dashboard/pkg/config"
	"github.com/directionless/osquery-review-dashboard/pkg/debuglog"
	"github.com/directionless/osquery-review-dashboard/pkg/github"
	"github.com/directionless/osquery-review-dashboard/pkg/web"
)

const name = "prdash"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is main without the exit, so tests can drive the flags.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print the version and exit")
	debug := fs.Bool("debug", false, "log every GitHub request (method, URL, status, duration; never headers) and every local request (Authorization redacted)")
	configPath := fs.String("config", "", "config file (default $XDG_CONFIG_HOME/prdash/config.json or ~/.config/prdash/config.json)")
	checkConfig := fs.Bool("check-config", false, "validate the config, print \"config ok\" and exit")
	noOpen := fs.Bool("no-open", false, "do not open the dashboard in a browser")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "%s\n\nUsage: %s [flags]\n\n", buildinfo.String(name), name)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *showVersion {
		fmt.Fprintln(stdout, buildinfo.String(name))
		return 0
	}

	logger := newLogger(stderr, *debug)
	slog.SetDefault(logger)

	path := *configPath
	if path == "" {
		var err error
		if path, err = config.DefaultPath(); err != nil {
			logger.Error("finding config", "err", err)
			return 1
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		logger.Error("loading config (see config.example.json in the repository for a template)", "path", path, "err", err)
		return 1
	}
	if *checkConfig {
		fmt.Fprintln(stdout, "config ok")
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := serve(ctx, cfg, logger, *debug, !*noOpen); err != nil {
		logger.Error("serving", "err", err)
		return 1
	}
	return 0
}

// serve runs the store and the HTTP server until ctx is cancelled.
func serve(ctx context.Context, cfg *config.Config, logger *slog.Logger, debug, open bool) error {
	var fetcher web.Fetcher
	token, err := tokenFromEnv(ctx)
	if err != nil {
		// Serve anyway: the page banner shows what to do about it.
		logger.Error("no GitHub token; the dashboard will show this error", "err", err)
		fetcher = failFetcher{err: err}
	} else {
		hc := &http.Client{Timeout: 60 * time.Second}
		if debug {
			hc.Transport = &loggingTransport{base: http.DefaultTransport, logger: logger}
		}
		fetcher = github.NewClient("https://api.github.com/graphql", token, hc)
	}
	store := web.NewStore(cfg, fetcher, time.Now)
	go store.Run(ctx)

	h := web.Handler(store, logger)
	if debug {
		h = debuglog.Wrap(h, logger)
	}
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           web.Guard(h, cfg.Listen),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute, // POST /refresh waits for the fetch
		IdleTimeout:       2 * time.Minute,
	}
	lc := net.ListenConfig{}
	ln, err := lc.Listen(ctx, "tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}
	url := "http://" + cfg.Listen + "/"
	logger.Info("serving dashboard", "url", url)
	if open {
		openBrowser(ctx, url, logger)
	}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutCtx); err != nil {
		// A slow handler outlived the grace period. The signal asked us to
		// stop, so cut the connections and still exit cleanly.
		logger.Warn("shutdown timed out; closing connections", "err", err)
		if err := srv.Close(); err != nil {
			logger.Warn("closing server", "err", err)
		}
	}
	return nil
}

func tokenFromEnv(ctx context.Context) (string, error) {
	ghPath, err := exec.LookPath("gh")
	if err != nil {
		ghPath = "gh" // not found; Token then reports "executable file not found"
	}
	return github.Token(ctx, os.Getenv, ghPath)
}

func openBrowser(ctx context.Context, url string, logger *slog.Logger) {
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	if err := exec.CommandContext(ctx, opener, url).Start(); err != nil {
		logger.Warn("could not open a browser", "opener", opener, "err", err)
	}
}

// failFetcher reports the same error for every fetch, so a missing token
// shows up in the page banner.
type failFetcher struct{ err error }

func (f failFetcher) Viewer(context.Context) (string, error) { return "", f.err }

func (f failFetcher) FetchOpenPRs(context.Context, config.Repo) ([]github.PR, error) {
	return nil, f.err
}

// loggingTransport logs each outgoing request: method, URL, status and
// duration. Never headers or bodies.
type loggingTransport struct {
	base   http.RoundTripper
	logger *slog.Logger
}

func (t *loggingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	start := time.Now()
	resp, err := t.base.RoundTrip(req)
	dur := time.Since(start).Round(time.Millisecond)
	if err != nil {
		t.logger.Debug("github request", "method", req.Method, "url", req.URL.String(), "err", err, "duration", dur)
		return nil, err
	}
	t.logger.Debug("github request", "method", req.Method, "url", req.URL.String(), "status", resp.StatusCode, "duration", dur)
	return resp, nil
}

func newLogger(w io.Writer, debug bool) *slog.Logger {
	level := slog.LevelInfo
	if debug {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
}
