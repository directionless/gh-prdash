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
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/directionless/gh-prdash/pkg/broker"
	"github.com/directionless/gh-prdash/pkg/buildinfo"
	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/engine"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/persona"
	"github.com/directionless/gh-prdash/pkg/review"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// stringList is a repeatable string flag.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(v string) error {
	*l = append(*l, v)
	return nil
}

func runReview(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(name+" review", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", configUsage)
	var personas, engines stringList
	fs.Var(&personas, "persona", "persona to run (repeatable; default all)")
	fs.Var(&engines, "engine", "engine to run (repeatable; default all)")
	force := fs.Bool("force", false, "review again even if a review of this head commit exists")
	debug := fs.Bool("debug", false, "log every request the token proxy forwards (method and path; never headers)")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "%s\n\nUsage: %s review [flags] <PR>...\n\nEach <PR> is a PR URL, owner/repo#N, or N (with exactly one configured repo).\nEach persona runs on one engine per PR; an engine runs up to its configured jobs at once.\nAn engine that hits a usage limit gets no more reviews this run.\n\n", buildinfo.String(name), name)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}

	logger := newLogger(stderr, *debug)
	slog.SetDefault(logger)
	cfg, ok := loadConfig(*configPath, logger)
	if !ok {
		return 1
	}
	if cfg.StoreURL == "" {
		logger.Error("reviews need a store: set store.url in the config")
		return 1
	}
	if err := reviewPRs(cfg, fs.Args(), personas, engines, *force, stdout, stderr); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

// reviewPRs runs the selected personas over each PR, one engine per review.
// Every target is checked before any work. It returns an error when any
// review failed or the run stopped early.
func reviewPRs(cfg *config.Config, targets []string, personaNames, engineNames []string, force bool, stdout, stderr io.Writer) error {
	keys := make([]reviews.PRKey, 0, len(targets))
	for _, t := range targets {
		key, err := review.ParseTarget(t, cfg.Repos)
		if err != nil {
			return err
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	personas, err := persona.LoadDir(cfg.PersonasDir)
	if err != nil {
		return err
	}
	if len(personas) == 0 {
		return fmt.Errorf("no personas in %s (copy personas.example/ there)", cfg.PersonasDir)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
	deps := review.Deps{
		FetchPR:  client.FetchPR,
		Repos:    repos,
		Store:    &gitx.Store{Dir: storeDir, URL: cfg.StoreURL},
		Exec:     engine.OSExec,
		Now:      time.Now,
		Out:      stdout,
		Progress: stderr,
	}
	engines := engine.Resolve(cfg.Engines)
	if cfg.TokenProxy {
		b, err := startBroker(ctx, engines, false)
		if err != nil {
			return err
		}
		if b != nil {
			defer func() { _ = b.Close() }()
			deps.Broker = b
		}
	}
	results, err := review.Run(ctx, deps, keys, personas, engines, review.Options{
		Personas: personaNames,
		Engines:  engineNames,
		Force:    force,
		Timeout:  cfg.ReviewTimeout,
	})
	failed := 0
	for _, r := range results {
		if r.Status == review.StatusFailed {
			failed++
		}
	}
	if failed > 0 {
		err = errors.Join(fmt.Errorf("%d of %d results failed", failed, len(results)), err)
	}
	return err
}

// startBroker starts the token proxy on the address containers reach the
// host on, with a port the system picks, over HTTPS when https is set
// (interactive codex needs it). With no engine in a container
// there is nothing to proxy, and it returns nil.
func startBroker(ctx context.Context, engines []engine.Engine, https bool) (*broker.Broker, error) {
	runtime := ""
	for _, e := range engines {
		if e.Sandbox != engine.SandboxContainer || e.Off {
			continue
		}
		if runtime != "" && e.Runtime != runtime {
			return nil, fmt.Errorf("token proxy: engines use different runtimes (%s, %s)", runtime, e.Runtime)
		}
		runtime = e.Runtime
	}
	if runtime == "" {
		return nil, nil
	}
	host, err := engine.BrokerHost(ctx, engine.OSExec, runtime)
	if err != nil {
		return nil, fmt.Errorf("%w (set \"token_proxy\": false to pass tokens into containers instead)", err)
	}
	b, err := broker.New(engine.BrokerUpstreams)
	if err != nil {
		return nil, err
	}
	if https {
		if _, err := b.StartTLS(ctx, host, net.JoinHostPort(host, "0")); err != nil {
			return nil, err
		}
	} else if err := b.Start(ctx, net.JoinHostPort(host, "0")); err != nil {
		return nil, err
	}
	slog.Info("token proxy listening", "url", b.URL())
	return b, nil
}
