// Package web holds the latest fetched PR data in memory and serves it.
package web

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/directionless/osquery-review-dashboard/pkg/config"
	"github.com/directionless/osquery-review-dashboard/pkg/derive"
	"github.com/directionless/osquery-review-dashboard/pkg/github"
)

const refreshTimeout = 60 * time.Second

// Fetcher is the part of the GitHub client the store needs.
type Fetcher interface {
	Viewer(ctx context.Context) (string, error)
	FetchOpenPRs(ctx context.Context, repo config.Repo) ([]github.PR, error)
}

// Snapshot is one consistent view of the dashboard data.
type Snapshot struct {
	Viewer    string
	Rows      []derive.Row
	FetchedAt time.Time
	Errors    []string // "owner/name: <err>"; also viewer lookup failure
	HasCLA    bool     // any configured repo has a CLA check
}

// Store holds the latest snapshot and refreshes it.
type Store struct {
	cfg     *config.Config
	fetcher Fetcher
	now     func() time.Time
	repos   map[string]config.Repo
	hasCLA  bool

	refreshMu sync.Mutex // serializes Refresh calls

	baseMu sync.Mutex
	stop   <-chan struct{} // closed when Run's context is done; nil before Run

	mu      sync.Mutex
	viewer  string                 // from the last successful lookup
	lastPRs map[string][]github.PR // last good PRs per "owner/name"
	current Snapshot
}

// NewStore returns a store with an empty snapshot; call Refresh or Run to fill it.
func NewStore(cfg *config.Config, f Fetcher, now func() time.Time) *Store {
	s := &Store{
		cfg:     cfg,
		fetcher: f,
		now:     now,
		repos:   map[string]config.Repo{},
		lastPRs: map[string][]github.PR{},
	}
	for _, r := range cfg.Repos {
		s.repos[r.String()] = r
		if r.CLACheck != nil {
			s.hasCLA = true
		}
	}
	s.current = Snapshot{HasCLA: s.hasCLA}
	return s
}

// Snapshot returns a copy of the current snapshot.
func (s *Store) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.current
	out.Rows = slices.Clone(s.current.Rows)
	out.Errors = slices.Clone(s.current.Errors)
	return out
}

type repoResult struct {
	prs []github.PR
	err error
}

// Refresh fetches every repo concurrently and rebuilds the snapshot. A repo
// that fails keeps its last good PRs and adds an entry to Errors.
func (s *Store) Refresh(ctx context.Context) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	var (
		wg        sync.WaitGroup
		viewer    string
		viewerErr error
	)
	results := make([]repoResult, len(s.cfg.Repos))
	wg.Add(1 + len(s.cfg.Repos))
	go func() {
		defer wg.Done()
		viewer, viewerErr = s.fetcher.Viewer(ctx)
	}()
	for i, r := range s.cfg.Repos {
		go func() {
			defer wg.Done()
			results[i].prs, results[i].err = s.fetcher.FetchOpenPRs(ctx, r)
		}()
	}
	wg.Wait()

	var errs []string
	s.mu.Lock()
	defer s.mu.Unlock()

	if viewerErr != nil {
		errs = append(errs, fmt.Sprintf("viewer: %v", viewerErr))
		slog.Warn("viewer lookup failed", "err", viewerErr)
	} else {
		s.viewer = viewer
	}
	for i, r := range s.cfg.Repos {
		key := r.String()
		if results[i].err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", key, results[i].err))
			slog.Warn("fetch failed", "repo", key, "err", results[i].err)
			continue
		}
		s.lastPRs[key] = results[i].prs
	}

	fetched := false
	for i := range s.cfg.Repos {
		if results[i].err == nil {
			fetched = true
		}
	}

	var all []github.PR
	for _, r := range s.cfg.Repos {
		all = append(all, s.lastPRs[r.String()]...)
	}
	now := s.now()
	fetchedAt := s.current.FetchedAt // only advances when some repo fetch succeeded
	if fetched {
		fetchedAt = now
	}
	s.current = Snapshot{
		Viewer:    s.viewer,
		Rows:      derive.BuildRows(all, s.viewer, s.repos, s.cfg.CopilotLogin, s.cfg.IgnoreLogins, now),
		FetchedAt: fetchedAt,
		Errors:    errs,
		HasCLA:    s.hasCLA,
	}
}

// RefreshNow refreshes on the context given to Run, not on a request's: an
// aborted browser request must not cancel the fetch, and shutting down must.
func (s *Store) RefreshNow() {
	s.baseMu.Lock()
	stop := s.stop
	s.baseMu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop: // nil before Run: never ready
			cancel()
		case <-ctx.Done():
		}
	}()
	s.Refresh(ctx)
}

// Run refreshes now, then every cfg.RefreshEvery until ctx is done.
func (s *Store) Run(ctx context.Context) {
	s.baseMu.Lock()
	s.stop = ctx.Done()
	s.baseMu.Unlock()
	s.Refresh(ctx)
	t := time.NewTicker(s.cfg.RefreshEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Refresh(ctx)
		}
	}
}
