// Package web holds the latest fetched PR data in memory and serves it.
package web

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/derive"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

const (
	refreshTimeout = 60 * time.Second
	// reviewTimeout bounds the review source within a refresh, so a dead
	// store remote can't hold every refresh for refreshTimeout.
	reviewTimeout = 20 * time.Second
)

// Fetcher is the part of the GitHub client the store needs.
type Fetcher interface {
	Viewer(ctx context.Context) (string, error)
	FetchOpenPRs(ctx context.Context, repo config.Repo) ([]github.PR, error)
}

// ReviewSource loads the stored LLM reviews and the current persona revisions.
type ReviewSource interface {
	Load(ctx context.Context) (byPR map[reviews.PRKey][]reviews.Review, personaRevs map[string]string, err error)
}

// reviewHost is where every dashboard PR lives.
const reviewHost = "github.com"

// Snapshot is one consistent view of the dashboard data.
type Snapshot struct {
	Viewer    string
	Rows      []derive.Row
	FetchedAt time.Time
	Errors    []string // "owner/name: <err>"; also viewer lookup failure
	HasCLA    bool     // any configured repo has a CLA check
	HasLLM    bool     // a review source is configured
}

// Store holds the latest snapshot and refreshes it.
type Store struct {
	cfg     *config.Config
	fetcher Fetcher
	src     ReviewSource // nil: no LLM column
	now     func() time.Time
	repos   map[string]config.Repo
	hasCLA  bool

	refreshMu sync.Mutex // serializes Refresh calls

	baseMu sync.Mutex
	stop   <-chan struct{} // closed when Run's context is done; nil before Run

	mu      sync.Mutex
	viewer  string                             // from the last successful lookup
	lastPRs map[string][]github.PR             // last good PRs per "owner/name"
	byPR    map[reviews.PRKey][]reviews.Review // last good reviews
	revs    map[string]string                  // persona revisions from the last good load
	current Snapshot
}

// NewStore returns a store with an empty snapshot; call Refresh or Run to fill
// it. A nil src hides the LLM column.
func NewStore(cfg *config.Config, f Fetcher, src ReviewSource, now func() time.Time) *Store {
	s := &Store{
		cfg:     cfg,
		fetcher: f,
		src:     src,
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
	s.current = Snapshot{HasCLA: s.hasCLA, HasLLM: src != nil}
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

// Refresh fetches every repo and the reviews concurrently and rebuilds the
// snapshot. A repo that fails keeps its last good PRs, and a review load that
// fails keeps the last good reviews; each adds an entry to Errors.
func (s *Store) Refresh(ctx context.Context) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()

	var (
		wg        sync.WaitGroup
		viewer    string
		viewerErr error
		byPR      map[reviews.PRKey][]reviews.Review
		revs      map[string]string
		srcErr    error
	)
	results := make([]repoResult, len(s.cfg.Repos))
	wg.Add(1 + len(s.cfg.Repos))
	if s.src != nil {
		wg.Go(func() {
			lctx, cancel := context.WithTimeout(ctx, reviewTimeout)
			defer cancel()
			byPR, revs, srcErr = s.src.Load(lctx)
		})
	}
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
	if s.src != nil {
		if srcErr != nil {
			errs = append(errs, fmt.Sprintf("reviews: %v", srcErr))
			slog.Warn("loading reviews failed", "err", srcErr)
		} else {
			s.byPR, s.revs = byPR, revs
		}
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
	rows := derive.BuildRows(all, s.viewer, s.repos, s.cfg.CopilotLogin, s.cfg.IgnoreLogins, now)
	if s.src != nil {
		derive.AttachLLM(rows, reviewHost, s.byPR, s.revs)
	}
	s.current = Snapshot{
		Viewer:    s.viewer,
		Rows:      rows,
		FetchedAt: fetchedAt,
		Errors:    errs,
		HasCLA:    s.hasCLA,
		HasLLM:    s.src != nil,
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
