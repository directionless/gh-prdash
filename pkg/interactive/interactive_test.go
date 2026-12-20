package interactive

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/engine"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

const (
	baseSHA = "0123456789abcdef0123456789abcdef01234567"
	headSHA = "89abcdef0123456789abcdef0123456789abcdef"
	// prSHA is what refs/heads/pr resolves to in the clone: the clone, not
	// the PR's metadata, is the starting point.
	prSHA = "fedcba9876543210fedcba9876543210fedcba98"
)

type fakeRepos struct{ clone string }

func (f *fakeRepos) Prepare(context.Context, gitx.PRRef) (string, error) { return "the diff\n", nil }
func (f *fakeRepos) Throwaway(_ context.Context, _ gitx.PRRef, parent string) (string, func(), error) {
	dir, err := os.MkdirTemp(parent, "clone-*")
	if err != nil {
		return "", nil, err
	}
	f.clone = dir
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}

type fakeStore struct {
	root    string
	syncErr error
	locked  bool
}

func (f *fakeStore) Lock(context.Context, time.Duration) (func(), error) {
	f.locked = true
	return func() { f.locked = false }, nil
}
func (f *fakeStore) Sync(context.Context) error { return f.syncErr }
func (f *fakeStore) Root() string               { return f.root }

type harness struct {
	d        Deps
	store    *fakeStore
	repos    *fakeRepos
	out      *bytes.Buffer
	warn     *bytes.Buffer
	gitCalls []string
	sessions []engine.Session
	sessErr  error
	events   []string
	key      reviews.PRKey
}

func newHarness(t *testing.T, withReviews bool) *harness {
	t.Helper()
	h := &harness{out: &bytes.Buffer{}, warn: &bytes.Buffer{}, repos: &fakeRepos{}}
	h.key = reviews.PRKey{Host: "github.com", Owner: "o", Repo: "r", Number: 7}
	root := t.TempDir()
	if withReviews {
		write := func(key reviews.PRKey, eng string, at time.Time) {
			r := reviews.Review{Engine: eng, Persona: "bugs", PersonaRev: "abc", Model: "m", HeadSHA: headSHA,
				Verdict: reviews.Green, Summary: "ok", CreatedAt: at, Details: "d"}
			p := filepath.Join(root, reviews.Path(key, eng, "bugs", headSHA))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, r.Marshal(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		write(h.key, "claude", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
		other := h.key
		other.Number = 8
		write(other, "codex", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	}
	h.store = &fakeStore{root: root}
	h.d = Deps{
		FetchPR: func(context.Context, string, string, int) (github.PRMeta, error) {
			return github.PRMeta{Repo: "o/r", Number: 7, Title: "T", Author: "a", HeadSHA: headSHA, BaseRef: "master", State: "OPEN"}, nil
		},
		Repos: h.repos,
		Store: h.store,
		Git: func(_ context.Context, dir string, args ...string) (string, error) {
			h.gitCalls = append(h.gitCalls, strings.Join(args, " "))
			h.events = append(h.events, "git "+args[0])
			if args[0] == "config" && args[len(args)-1] == "user.name" {
				return "Pat Example\n", nil
			}
			if args[0] == "config" && args[len(args)-1] == "user.email" {
				return "pat@example.com\n", nil
			}
			if args[0] == "rev-parse" {
				if args[len(args)-1] == "refs/heads/pr" {
					return prSHA + "\n", nil
				}
				return baseSHA + "\n", nil
			}
			return "", nil
		},
		Session: func(_ context.Context, s engine.Session) error {
			h.events = append(h.events, "session")
			h.sessions = append(h.sessions, s)
			p := filepath.Join(s.OutDir, "pr", "0001-x.patch")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("patch"), 0o644); err != nil {
				t.Fatal(err)
			}
			return h.sessErr
		},
		Out:  h.out,
		Warn: h.warn,
	}
	return h
}

func TestRunPassesSession(t *testing.T) {
	h := newHarness(t, true)
	o, err := Run(t.Context(), h.d, h.key, Options{Model: "opus"})
	if err != nil {
		t.Fatal(err)
	}
	if len(h.sessions) != 1 {
		t.Fatalf("sessions = %d", len(h.sessions))
	}
	s := h.sessions[0]
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(s.OutDir)) })
	if s.BaseStart != baseSHA || s.PRStart != prSHA || s.Model != "opus" {
		t.Errorf("session = %+v", s)
	}
	ents, err := os.ReadDir(filepath.Join(s.ContextDir, "reviews"))
	if err != nil || len(ents) != 1 {
		t.Errorf("reviews = %v, %v", ents, err)
	}
	if !strings.Contains(s.Prompt, "on `pr`") {
		t.Errorf("prompt = %q", s.Prompt)
	}
	for _, c := range h.gitCalls {
		if strings.HasPrefix(c, "checkout") {
			t.Errorf("unexpected %q", c)
		}
	}
	if len(o.Branches) != 1 || o.Branches[0].Name != "pr" || o.Branches[0].Patches != 1 {
		t.Errorf("output = %+v", o)
	}
	if _, err := os.Stat(s.WorkDir); !os.IsNotExist(err) {
		t.Errorf("clone still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(s.OutDir)); err != nil {
		t.Errorf("tmp gone: %v", err)
	}
	if fi, err := os.Stat(s.OutDir); err != nil || fi.Mode().Perm() != 0o777 {
		t.Errorf("out dir = %v, %v", fi, err)
	}
	if h.out.Len() == 0 {
		t.Error("no instructions printed")
	}
}

func TestRunBase(t *testing.T) {
	h := newHarness(t, true)
	if _, err := Run(t.Context(), h.d, h.key, Options{Base: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(h.sessions[0].OutDir)) })
	want := []string{"git rev-parse", "git config", "git config", "git rev-parse", "git checkout", "session"}
	if strings.Join(h.events, ",") != strings.Join(want, ",") {
		t.Errorf("events = %v", h.events)
	}
	if !slicesContains(h.gitCalls, "checkout --quiet master") || !slicesContains(h.gitCalls, "rev-parse --verify refs/heads/pr") {
		t.Errorf("git calls = %v", h.gitCalls)
	}
	if !strings.Contains(h.sessions[0].Prompt, "on `master`") {
		t.Errorf("prompt = %q", h.sessions[0].Prompt)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestRunSessionFails(t *testing.T) {
	h := newHarness(t, true)
	h.sessErr = errors.New("boom")
	o, err := Run(t.Context(), h.d, h.key, Options{})
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(h.sessions[0].OutDir)) })
	if len(o.Branches) != 1 || o.Branches[0].Patches != 1 {
		t.Errorf("output = %+v", o)
	}
	if h.out.Len() == 0 {
		t.Error("no instructions printed")
	}
}

func TestRunSyncFails(t *testing.T) {
	h := newHarness(t, true)
	h.store.syncErr = errors.New("offline")
	if _, err := Run(t.Context(), h.d, h.key, Options{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(h.sessions[0].OutDir)) })
	if !strings.Contains(h.warn.String(), "offline") {
		t.Errorf("warn = %q", h.warn.String())
	}
	if len(h.sessions) != 1 {
		t.Errorf("sessions = %d", len(h.sessions))
	}
}

func TestRunNoReviews(t *testing.T) {
	h := newHarness(t, false)
	if _, err := Run(t.Context(), h.d, h.key, Options{}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(h.sessions[0].OutDir)) })
	if !strings.Contains(h.sessions[0].Prompt, "no reviews") {
		t.Errorf("prompt = %q", h.sessions[0].Prompt)
	}
}

func TestRunHarnessExitWarns(t *testing.T) {
	h := newHarness(t, true)
	h.sessErr = &engine.HarnessExitError{Err: errors.New("engine \"claude\": the session ended with exit status 3")}
	o, err := Run(t.Context(), h.d, h.key, Options{})
	if err != nil {
		t.Fatalf("err = %v, want nil: the harness ran", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(o.Dir)) })
	if !strings.Contains(h.warn.String(), "warning") || !strings.Contains(h.warn.String(), "exit status 3") {
		t.Errorf("warn = %q", h.warn.String())
	}
	if !strings.Contains(h.out.String(), "git am") {
		t.Errorf("instructions = %q", h.out.String())
	}
}

// Cancelled: the container may still be writing, so out is left alone.
func TestRunCancelledLeavesOut(t *testing.T) {
	h := newHarness(t, true)
	ctx, cancel := context.WithCancel(t.Context())
	session := h.d.Session
	h.d.Session = func(ctx context.Context, s engine.Session) error {
		if err := session(ctx, s); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/", filepath.Join(s.OutDir, "link")); err != nil {
			t.Fatal(err)
		}
		cancel()
		return context.Canceled
	}
	o, err := Run(ctx, h.d, h.key, Options{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	out := h.sessions[0].OutDir
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(out)) })
	if _, err := os.Lstat(filepath.Join(out, "link")); err != nil {
		t.Errorf("link removed: %v", err)
	}
	if o.Dir != out || !strings.Contains(h.warn.String(), out) {
		t.Errorf("output %+v, warn %q", o, h.warn.String())
	}
	if h.out.Len() != 0 {
		t.Errorf("instructions printed: %q", h.out.String())
	}
}

func TestRunNoChangesDeletesTemp(t *testing.T) {
	h := newHarness(t, false)
	h.d.Session = func(_ context.Context, s engine.Session) error {
		h.sessions = append(h.sessions, s)
		return nil
	}
	if _, err := Run(t.Context(), h.d, h.key, Options{}); err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Dir(h.sessions[0].OutDir)
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		_ = os.RemoveAll(tmp)
		t.Errorf("temp dir %s still exists: %v", tmp, err)
	}
	if !strings.Contains(h.out.String(), "no changes") {
		t.Errorf("out = %q", h.out.String())
	}
}

func TestRunPassesGitIdentity(t *testing.T) {
	h := newHarness(t, false)
	o, err := Run(t.Context(), h.d, h.key, Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(h.sessions[0].OutDir)) })
	if s := h.sessions[0]; s.GitName != "Pat Example" || s.GitEmail != "pat@example.com" {
		t.Errorf("identity = %q <%q>", s.GitName, s.GitEmail)
	}
	if o.ResetAuthor {
		t.Error("ResetAuthor set with a usable identity")
	}
}
