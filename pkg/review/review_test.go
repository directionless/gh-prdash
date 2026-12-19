package review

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
	"github.com/directionless/gh-prdash/pkg/persona"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

const head = "0123456789abcdef0123456789abcdef01234567"

var key = reviews.PRKey{Host: "github.com", Owner: "o", Repo: "r", Number: 5}

type commit struct{ rel, msg, data string }

type fakeRepos struct {
	prepared, throwaways, cleanups int
	parents                        []string
}

func (f *fakeRepos) Prepare(context.Context, gitx.PRRef) (string, error) {
	f.prepared++
	return "+change\n", nil
}

func (f *fakeRepos) Throwaway(_ context.Context, _ gitx.PRRef, parent string) (string, func(), error) {
	f.throwaways++
	f.parents = append(f.parents, parent)
	return "/throwaway", func() { f.cleanups++ }, nil
}

type fakeStore struct {
	root    string
	commits []commit
	pushes  int
	pushErr error
	ahead   int // unpushed commits
	locked  bool
	lockErr error
}

func (s *fakeStore) Lock(context.Context, time.Duration) (func(), error) {
	if s.lockErr != nil {
		return nil, s.lockErr
	}
	if s.locked {
		panic("store lock taken twice")
	}
	s.locked = true
	return func() { s.locked = false }, nil
}

// mustHoldLock panics when the store is used outside its lock.
func (s *fakeStore) mustHoldLock() {
	if !s.locked {
		panic("store used without its lock")
	}
}

func (s *fakeStore) Sync(context.Context) error         { s.mustHoldLock(); return nil }
func (s *fakeStore) Root() string                       { return s.root }
func (s *fakeStore) Ahead(context.Context) (int, error) { return s.ahead, nil }
func (s *fakeStore) Push(context.Context) error {
	s.mustHoldLock()
	s.pushes++
	if s.pushErr == nil {
		s.ahead = 0
	}
	return s.pushErr
}
func (s *fakeStore) Commit(_ context.Context, rel string, data []byte, msg string) error {
	s.mustHoldLock()
	s.commits = append(s.commits, commit{rel, msg, string(data)})
	s.ahead++
	return nil
}

type env struct {
	d     Deps
	repos *fakeRepos
	store *fakeStore
	out   *bytes.Buffer
}

func newEnv(t *testing.T, exec engine.Exec) env {
	t.Helper()
	e := env{repos: &fakeRepos{}, store: &fakeStore{root: t.TempDir()}, out: &bytes.Buffer{}}
	e.d = Deps{
		FetchPR: func(context.Context, string, string, int) (github.PRMeta, error) {
			return github.PRMeta{Repo: "o/r", Number: 5, Title: "T", HeadSHA: head, BaseRef: "master", State: "OPEN"}, nil
		},
		Repos: e.repos, Store: e.store, Exec: exec, Out: e.out,
		Now: func() time.Time { return time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC) },
	}
	return e
}

var eng = engine.Engine{Name: "fake", Model: "m1", Sandbox: engine.SandboxNone, Command: []string{"fake"}}

func personas() []persona.Persona {
	return []persona.Persona{
		{Name: "slop", Context: persona.ContextDiff, Body: "b", Rev: "rev-slop"},
		{Name: "security", Context: persona.ContextRepo, Body: "b", Rev: "rev-sec"},
	}
}

func good(context.Context, []string, string, []string, string) (string, error) {
	return "VERDICT: yellow\nSUMMARY: some concerns\n\n## Details\nstuff\n", nil
}

func TestRunWritesAndPushes(t *testing.T) {
	e := newEnv(t, good)
	res, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Persona != "security" || res[1].Persona != "slop" || res[0].Status != StatusDone {
		t.Fatalf("results: %+v", res)
	}
	if len(e.store.commits) != 2 || e.store.pushes != 1 || e.repos.prepared != 1 {
		t.Fatalf("commits %d pushes %d prepared %d", len(e.store.commits), e.store.pushes, e.repos.prepared)
	}
	c := e.store.commits[0]
	if c.rel != "reviews/github.com/o/r/5/fake.security.01234567.md" || c.msg != "review: o/r#5 fake·security @01234567" {
		t.Fatalf("commit: %+v", c)
	}
	for _, w := range []string{"persona_rev: rev-sec", "head_sha: " + head, "model: m1", "verdict: yellow", "summary: some concerns", "stuff"} {
		if !strings.Contains(c.data, w) {
			t.Errorf("review lacks %q:\n%s", w, c.data)
		}
	}
	if e.repos.throwaways != 1 || e.repos.cleanups != 1 {
		t.Fatalf("throwaways %d cleanups %d", e.repos.throwaways, e.repos.cleanups)
	}
	if _, err := os.Stat(e.repos.parents[0]); !os.IsNotExist(err) {
		t.Fatalf("temp parent not removed: %v", err)
	}
	if !strings.Contains(e.out.String(), "fake·security: yellow — some concerns\n") {
		t.Fatalf("output: %q", e.out.String())
	}
}

func TestRunSkipsExistingAndForce(t *testing.T) {
	e := newEnv(t, good)
	rel := reviews.Path(key, "fake", "slop", head)
	full := filepath.Join(e.store.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	ps := personas()[:1]
	res, err := Run(t.Context(), e.d, key, ps, []engine.Engine{eng}, Options{})
	if err != nil || res[0].Status != StatusSkipped || len(e.store.commits) != 0 || e.store.pushes != 0 {
		t.Fatalf("%+v %v commits %d pushes %d", res, err, len(e.store.commits), e.store.pushes)
	}
	if e.repos.prepared != 0 {
		t.Fatalf("all pairs skipped but the repo was prepared %d times", e.repos.prepared)
	}
	if !strings.Contains(e.out.String(), "fake·slop: skipped (already reviewed at 01234567)") {
		t.Fatalf("output: %q", e.out.String())
	}

	// An earlier run's push failed: this all-skipped run pushes it.
	e.store.ahead = 1
	res, err = Run(t.Context(), e.d, key, ps, []engine.Engine{eng}, Options{})
	if err != nil || res[0].Status != StatusSkipped || e.store.pushes != 1 || e.store.ahead != 0 || e.repos.prepared != 0 {
		t.Fatalf("ahead: %+v %v pushes %d ahead %d prepared %d", res, err, e.store.pushes, e.store.ahead, e.repos.prepared)
	}

	res, err = Run(t.Context(), e.d, key, ps, []engine.Engine{eng}, Options{Force: true})
	if err != nil || res[0].Status != StatusDone || len(e.store.commits) != 1 || e.store.pushes != 2 || e.repos.prepared != 1 {
		t.Fatalf("force: %+v %v pushes %d prepared %d", res, err, e.store.pushes, e.repos.prepared)
	}
}

func TestRunFailureContinues(t *testing.T) {
	n := 0
	e := newEnv(t, func(ctx context.Context, a []string, d string, env []string, in string) (string, error) {
		n++
		if n == 1 {
			return "", errors.New("boom")
		}
		return good(ctx, a, d, env, in)
	})
	res, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Status != StatusFailed || res[0].Err == nil || res[1].Status != StatusDone || len(e.store.commits) != 1 || e.store.pushes != 1 {
		t.Fatalf("%+v commits %d", res, len(e.store.commits))
	}
	if !strings.Contains(e.out.String(), "fake·security: failed: ") {
		t.Fatalf("output: %q", e.out.String())
	}
}

func TestRunNothingOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	e := newEnv(t, func(ctx context.Context, _ []string, _ string, _ []string, _ string) (string, error) {
		cancel()
		return "VERDICT: green\nSUMMARY: x\n", ctx.Err()
	})
	res, err := Run(ctx, e.d, key, personas()[1:], []engine.Engine{eng}, Options{})
	if err == nil || !strings.Contains(err.Error(), "stopped") || strings.Contains(err.Error(), "locally") {
		t.Fatalf("err: %v", err)
	}
	if res[0].Status != StatusFailed || len(e.store.commits) != 0 || e.store.pushes != 0 || e.repos.cleanups != 1 {
		t.Fatalf("%+v commits %d cleanups %d", res, len(e.store.commits), e.repos.cleanups)
	}
}

func TestRunStoppedKeepsCommits(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	n := 0
	e := newEnv(t, func(ctx context.Context, a []string, d string, env []string, in string) (string, error) {
		n++
		if n == 2 {
			cancel()
			return "", ctx.Err()
		}
		return good(ctx, a, d, env, in)
	})
	_, err := Run(ctx, e.d, key, personas(), []engine.Engine{eng}, Options{})
	if err == nil || !strings.Contains(err.Error(), "stopped") || !strings.Contains(err.Error(), "kept locally and the next run pushes them") {
		t.Fatalf("err: %v", err)
	}
	if len(e.store.commits) != 1 || e.store.pushes != 0 {
		t.Fatalf("commits %d pushes %d", len(e.store.commits), e.store.pushes)
	}
}

func TestRunPushFails(t *testing.T) {
	e := newEnv(t, good)
	e.store.pushErr = errors.New("denied")
	res, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{})
	if err == nil || !strings.Contains(err.Error(), "locally") || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("err: %v", err)
	}
	if len(e.store.commits) != 2 || len(res) != 2 || e.out.Len() == 0 {
		t.Fatalf("commits %d results %d", len(e.store.commits), len(res))
	}
}

func TestRunRejectsBeforeWork(t *testing.T) {
	e := newEnv(t, good)
	if _, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{Personas: []string{"nope"}}); err == nil {
		t.Fatal("unknown persona accepted")
	}
	if _, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{Engines: []string{"nope"}}); err == nil {
		t.Fatal("unknown engine accepted")
	}
	if e.repos.prepared != 0 {
		t.Fatal("work done before validation")
	}
	e.d.FetchPR = func(context.Context, string, string, int) (github.PRMeta, error) {
		return github.PRMeta{State: "MERGED"}, nil
	}
	if _, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{}); err == nil || e.repos.prepared != 0 {
		t.Fatalf("closed PR: %v", err)
	}
}

func TestRunStoreBusy(t *testing.T) {
	e := newEnv(t, good)
	e.store.lockErr = gitx.ErrBusy
	_, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{})
	if !errors.Is(err, gitx.ErrBusy) || e.repos.prepared != 0 {
		t.Fatalf("err %v prepared %d", err, e.repos.prepared)
	}
}

func TestRunStripsControlFromOutput(t *testing.T) {
	n := 0
	e := newEnv(t, func(context.Context, []string, string, []string, string) (string, error) {
		n++
		if n == 1 {
			return "", errors.New("engine \"fake\": exit 1: \x1b]52;c;cGF5bG9hZA==\x07evil\nmore")
		}
		return "VERDICT: green\nSUMMARY: fine \x1b[2J\x1b]0;title\x07now\n", nil
	})
	if _, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{}); err != nil {
		t.Fatal(err)
	}
	out := e.out.String()
	if strings.ContainsAny(out, "\x1b\x07") || strings.Count(out, "\n") != 2 {
		t.Fatalf("control characters reached the output: %q", out)
	}
	if !strings.Contains(out, "]52;c;cGF5bG9hZA==evil more") || !strings.Contains(out, "fine [2J]0;titlenow") {
		t.Fatalf("output: %q", out)
	}
	if !strings.Contains(e.store.commits[0].data, "summary: fine [2J]0;titlenow") {
		t.Fatalf("stored summary not clean: %q", e.store.commits[0].data)
	}
}

// Status lines go to Progress, never to Out: phases, each pair starting and
// finishing with its position, and the push.
func TestRunProgress(t *testing.T) {
	e := newEnv(t, good)
	var prog bytes.Buffer
	e.d.Progress = &prog
	if _, err := Run(t.Context(), e.d, key, personas(), []engine.Engine{eng}, Options{}); err != nil {
		t.Fatal(err)
	}
	got := prog.String()
	for _, w := range []string{
		"fetching o/r#5\n",
		"syncing review store\n",
		"fetching o/r at 01234567",
		"[1/2] fake·security: running (repo context, sandbox none)\n",
		"[1/2] fake·security: finished in ",
		"[2/2] fake·slop: running (diff context, sandbox none)\n",
		"pushing 2 review commit(s)\n",
	} {
		if !strings.Contains(got, w) {
			t.Errorf("progress lacks %q:\n%s", w, got)
		}
	}
	if strings.Contains(e.out.String(), "running") {
		t.Errorf("status leaked into results: %q", e.out.String())
	}
}

// A slow engine is reported while it runs, so it can be told from a hung one.
func TestRunHeartbeat(t *testing.T) {
	slow := func(ctx context.Context, argv []string, dir string, env []string, stdin string) (string, error) {
		time.Sleep(60 * time.Millisecond)
		return good(ctx, argv, dir, env, stdin)
	}
	e := newEnv(t, slow)
	var prog bytes.Buffer
	e.d.Progress = &prog
	e.d.Heartbeat = 10 * time.Millisecond
	if _, err := Run(t.Context(), e.d, key, personas()[:1], []engine.Engine{eng}, Options{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(prog.String(), "[1/1] fake·slop: still running (") {
		t.Fatalf("no heartbeat:\n%s", prog.String())
	}
}
