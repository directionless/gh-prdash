package web

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/derive"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

var _ Fetcher = (*github.Client)(nil)

type fakeFetcher struct {
	mu        sync.Mutex
	viewer    string
	viewerErr error
	prs       map[string][]github.PR
	errs      map[string]error
}

func (f *fakeFetcher) Viewer(context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.viewer, f.viewerErr
}

func (f *fakeFetcher) FetchOpenPRs(_ context.Context, r config.Repo) ([]github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.errs[r.String()]; err != nil {
		return nil, err
	}
	return f.prs[r.String()], nil
}

func (f *fakeFetcher) set(errs map[string]error, prs map[string][]github.PR) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs, f.prs = errs, prs
}

func testCfg() *config.Config {
	return &config.Config{
		Repos:        []config.Repo{{Owner: "o", Name: "a"}, {Owner: "o", Name: "b"}},
		RefreshEvery: time.Hour,
	}
}

func pr(repo string, n int, author string) github.PR {
	return github.PR{Repo: repo, Number: n, Author: author, Title: "t", URL: "https://x/" + repo, CreatedAt: time.Unix(1000, 0)}
}

func fixedNow() time.Time { return time.Unix(5000, 0) }

func TestRefreshPartialFailure(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(map[string]error{"o/b": errors.New("boom")},
		map[string][]github.PR{"o/a": {pr("o/a", 1, "x"), pr("o/a", 2, "y")}})
	s := NewStore(testCfg(), f, nil, fixedNow)
	s.Refresh(t.Context())

	snap := s.Snapshot()
	if len(snap.Rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(snap.Rows))
	}
	if len(snap.Errors) != 1 || !hasPrefix(snap.Errors[0], "o/b:") {
		t.Fatalf("errors = %v", snap.Errors)
	}
	if !snap.FetchedAt.Equal(fixedNow()) {
		t.Fatalf("FetchedAt = %v", snap.FetchedAt)
	}

	f.set(map[string]error{"o/a": errors.New("down")},
		map[string][]github.PR{"o/b": {pr("o/b", 3, "z")}})
	s.Refresh(t.Context())
	snap = s.Snapshot()
	if len(snap.Rows) != 3 {
		t.Fatalf("rows = %d, want 3 (a last-good + b)", len(snap.Rows))
	}
	if len(snap.Errors) != 1 || !hasPrefix(snap.Errors[0], "o/a:") {
		t.Fatalf("errors = %v", snap.Errors)
	}
}

func hasPrefix(s, p string) bool { return len(s) >= len(p) && s[:len(p)] == p }

func TestRefreshViewerFailure(t *testing.T) {
	f := &fakeFetcher{viewerErr: errors.New("no auth")}
	f.set(nil, map[string][]github.PR{"o/a": {pr("o/a", 1, "")}})
	s := NewStore(testCfg(), f, nil, fixedNow)
	s.Refresh(t.Context())
	snap := s.Snapshot()
	if len(snap.Errors) == 0 {
		t.Fatal("want an error for viewer failure")
	}
	if snap.Viewer != "" {
		t.Fatalf("viewer = %q", snap.Viewer)
	}
	if len(snap.Rows) != 1 {
		t.Fatalf("rows = %d", len(snap.Rows))
	}
	for _, r := range snap.Rows {
		if r.Lane == derive.LaneMine {
			t.Fatal("row landed in mine lane with empty viewer")
		}
	}
}

func TestViewerKeptFromLastSuccess(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	s := NewStore(testCfg(), f, nil, fixedNow)
	s.Refresh(t.Context())
	f.mu.Lock()
	f.viewer, f.viewerErr = "", errors.New("flaky")
	f.mu.Unlock()
	s.Refresh(t.Context())
	snap := s.Snapshot()
	if snap.Viewer != "me" {
		t.Fatalf("viewer = %q, want me", snap.Viewer)
	}
	if len(snap.Errors) != 1 {
		t.Fatalf("errors = %v", snap.Errors)
	}
}

func TestSnapshotBeforeRefreshAndHasCLA(t *testing.T) {
	cfg := testCfg()
	s := NewStore(cfg, &fakeFetcher{}, nil, fixedNow)
	snap := s.Snapshot()
	if len(snap.Rows) != 0 || !snap.FetchedAt.IsZero() || snap.HasCLA {
		t.Fatalf("unexpected early snapshot %+v", snap)
	}
	cfg.Repos[1].CLACheck = regexp.MustCompile("cla")
	s = NewStore(cfg, &fakeFetcher{}, nil, fixedNow)
	if !s.Snapshot().HasCLA {
		t.Fatal("HasCLA should be true before first refresh")
	}
}

func TestSnapshotConcurrent(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(nil, map[string][]github.PR{"o/a": {pr("o/a", 1, "x")}})
	s := NewStore(testCfg(), f, nil, fixedNow)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(2)
		go func() { defer wg.Done(); s.Refresh(t.Context()) }()
		go func() {
			defer wg.Done()
			for range 20 {
				_ = s.Snapshot()
			}
		}()
	}
	wg.Wait()
	if len(s.Snapshot().Rows) != 1 {
		t.Fatal("want 1 row")
	}
}

func TestRunRefreshesUntilCancelled(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	cfg := testCfg()
	cfg.RefreshEvery = 5 * time.Millisecond
	s := NewStore(cfg, f, nil, time.Now)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { s.Run(ctx); close(done) }()
	deadline := time.After(2 * time.Second)
	for s.Snapshot().FetchedAt.IsZero() {
		select {
		case <-deadline:
			t.Fatal("no refresh")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return")
	}
}

func TestFetchedAtOnlyAdvancesOnSuccess(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(map[string]error{"o/a": errors.New("down"), "o/b": errors.New("down")}, nil)
	clock := time.Unix(5000, 0)
	s := NewStore(testCfg(), f, nil, func() time.Time { return clock })
	s.Refresh(t.Context())
	snap := s.Snapshot()
	if !snap.FetchedAt.IsZero() || len(snap.Errors) != 2 {
		t.Fatalf("all failed: FetchedAt = %v, errors = %v", snap.FetchedAt, snap.Errors)
	}

	clock = time.Unix(6000, 0)
	f.set(map[string]error{"o/b": errors.New("down")}, map[string][]github.PR{"o/a": {pr("o/a", 1, "x")}})
	s.Refresh(t.Context())
	if got := s.Snapshot().FetchedAt; !got.Equal(clock) {
		t.Fatalf("one repo ok: FetchedAt = %v, want %v", got, clock)
	}

	clock = time.Unix(7000, 0)
	f.set(map[string]error{"o/a": errors.New("down"), "o/b": errors.New("down")}, nil)
	s.Refresh(t.Context())
	snap = s.Snapshot()
	if !snap.FetchedAt.Equal(time.Unix(6000, 0)) || len(snap.Errors) != 2 || len(snap.Rows) != 1 {
		t.Fatalf("all failed after success: FetchedAt = %v, errors = %v, rows = %d", snap.FetchedAt, snap.Errors, len(snap.Rows))
	}
}

type fakeSource struct {
	mu       sync.Mutex
	byPR     map[reviews.PRKey][]reviews.Review
	revs     map[string]string
	err      error
	deadline time.Time // of the last Load's context
}

func (f *fakeSource) Load(ctx context.Context) (map[reviews.PRKey][]reviews.Review, map[string]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deadline, _ = ctx.Deadline()
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.byPR, f.revs, nil
}

func (f *fakeSource) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// oneReview is a source with a current-head green review of o/a#1.
func oneReview() *fakeSource {
	return &fakeSource{
		byPR: map[reviews.PRKey][]reviews.Review{
			{Host: "github.com", Owner: "o", Repo: "a", Number: 1}: {{Engine: "claude", Persona: "security", Verdict: reviews.Green, CreatedAt: time.Unix(1, 0)}},
		},
		revs: map[string]string{},
	}
}

func TestReviewSourceErrorKeepsLast(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(nil, map[string][]github.PR{"o/a": {pr("o/a", 1, "x")}})
	src := oneReview()
	s := NewStore(testCfg(), f, src, fixedNow)
	s.Refresh(t.Context())
	snap := s.Snapshot()
	if !snap.HasLLM || len(snap.Rows) != 1 || len(snap.Rows[0].LLM) != 1 {
		t.Fatalf("first snapshot: HasLLM=%v rows=%+v", snap.HasLLM, snap.Rows)
	}
	if len(snap.Errors) != 0 {
		t.Fatalf("errors = %v", snap.Errors)
	}

	src.fail(errors.New("pull failed"))
	s.Refresh(t.Context())
	snap = s.Snapshot()
	if len(snap.Rows) != 1 || len(snap.Rows[0].LLM) != 1 || snap.Rows[0].LLM[0].Persona != "security" {
		t.Fatalf("review not kept: %+v", snap.Rows)
	}
	if len(snap.Errors) != 1 || snap.Errors[0] != "reviews: pull failed" {
		t.Fatalf("errors = %v", snap.Errors)
	}
}

func TestReviewSourceTimeout(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(nil, map[string][]github.PR{"o/a": {pr("o/a", 1, "x")}})
	src := oneReview()
	s := NewStore(testCfg(), f, src, fixedNow)
	s.Refresh(t.Context())
	if latest := time.Now().Add(reviewTimeout); src.deadline.IsZero() || src.deadline.After(latest) {
		t.Fatalf("review source deadline %v, want by %v", src.deadline, latest)
	}
}

func TestNoReviewSource(t *testing.T) {
	f := &fakeFetcher{viewer: "me"}
	f.set(nil, map[string][]github.PR{"o/a": {pr("o/a", 1, "x")}})
	s := NewStore(testCfg(), f, nil, fixedNow)
	s.Refresh(t.Context())
	if snap := s.Snapshot(); snap.HasLLM || snap.Rows[0].LLM != nil {
		t.Fatalf("HasLLM=%v LLM=%+v", snap.HasLLM, snap.Rows[0].LLM)
	}
}
