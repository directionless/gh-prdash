package gitx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func gitEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

func bareRemote(t *testing.T) string {
	t.Helper()
	gitEnv(t)
	p := filepath.Join(t.TempDir(), "remote.git")
	if _, err := Run(t.Context(), "", "init", "--bare", p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStoreCloneCommitPush(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "a", "store"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(t.Context(), "reviews/x.md", []byte("hi\n"), "review: x"); err != nil {
		t.Fatal(err)
	}
	if err := s.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	other := Store{Dir: filepath.Join(t.TempDir(), "other"), URL: remote}
	if err := other.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(other.Dir, "reviews", "x.md"))
	if err != nil || string(b) != "hi\n" {
		t.Fatalf("got %q, %v", b, err)
	}
	msg, err := Run(t.Context(), other.Dir, "log", "-1", "--format=%s")
	if err != nil || msg != "review: x" {
		t.Fatalf("got %q, %v", msg, err)
	}
}

func TestStoreSyncPulls(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	other := Store{Dir: filepath.Join(t.TempDir(), "o"), URL: remote}
	if err := other.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := other.Commit(t.Context(), "a.md", []byte("a"), "add a"); err != nil {
		t.Fatal(err)
	}
	if err := other.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "a.md")); err != nil {
		t.Fatal(err)
	}
}

func TestStoreRefusesDirty(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Dir, "junk"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := s.Sync(t.Context())
	if err == nil || !strings.Contains(err.Error(), s.Dir) {
		t.Fatalf("want error naming %s, got %v", s.Dir, err)
	}
}

func TestStoreNotARepo(t *testing.T) {
	gitEnv(t)
	dir := t.TempDir()
	s := Store{Dir: dir, URL: "unused"}
	err := s.Sync(t.Context())
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("want error naming %s, got %v", dir, err)
	}
}

func TestStoreInsideAnotherRepo(t *testing.T) {
	gitEnv(t)
	parent := t.TempDir()
	mustGit(t, parent, "init", "--quiet")
	dir := filepath.Join(parent, "cache", "store")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	s := Store{Dir: dir, URL: "unused"}
	err := s.Sync(t.Context())
	if err == nil || !strings.Contains(err.Error(), dir) {
		t.Fatalf("want error naming %s, got %v", dir, err)
	}
}

func TestStoreCommitRejectsEscape(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"", "/etc/x", "../x", "a/../../x", "."} {
		if err := s.Commit(t.Context(), rel, []byte("x"), "m"); err == nil {
			t.Errorf("rel %q: want error", rel)
		}
	}
}

func TestPushFailureKeepsCommits(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	gone := remote + ".gone"
	if err := os.Rename(remote, gone); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(t.Context(), "r/x.md", []byte("x"), "review: keep"); err != nil {
		t.Fatal(err)
	}
	if err := s.Push(t.Context()); err == nil {
		t.Fatal("want push error")
	}
	if err := os.Rename(gone, remote); err != nil {
		t.Fatal(err)
	}
	if err := s.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	msg, err := Run(t.Context(), remote, "log", "-1", "--format=%s", "HEAD")
	if err != nil || msg != "review: keep" {
		t.Fatalf("got %q, %v", msg, err)
	}
}

func TestStoreAhead(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	ahead := func(want int) {
		t.Helper()
		n, err := s.Ahead(t.Context())
		if err != nil || n != want {
			t.Fatalf("Ahead = %d, %v; want %d", n, err, want)
		}
	}
	ahead(0) // empty clone
	if err := s.Commit(t.Context(), "a.md", []byte("a"), "add a"); err != nil {
		t.Fatal(err)
	}
	ahead(1) // no upstream yet
	if err := s.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	ahead(0)
	for _, n := range []string{"b.md", "c.md"} {
		if err := s.Commit(t.Context(), n, []byte(n), "add "+n); err != nil {
			t.Fatal(err)
		}
	}
	ahead(2)
}

// failCommits makes every commit in the clone at dir fail, with a pre-commit
// hook that exits 1.
func failCommits(t *testing.T, dir string) {
	t.Helper()
	hooks := t.TempDir()
	if err := os.WriteFile(filepath.Join(hooks, "pre-commit"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "config", "core.hooksPath", hooks)
}

func TestStoreCommitFailureLeavesClean(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(t.Context(), "r/kept.md", []byte("v1"), "add kept"); err != nil {
		t.Fatal(err)
	}
	failCommits(t, s.Dir)

	if err := s.Commit(t.Context(), "r/new/x.md", []byte("x"), "add x"); err == nil {
		t.Fatal("want commit error")
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "r", "new", "x.md")); !os.IsNotExist(err) {
		t.Fatalf("new file left behind: %v", err)
	}
	if err := s.Commit(t.Context(), "r/kept.md", []byte("v2"), "change kept"); err == nil {
		t.Fatal("want commit error")
	}
	if b, err := os.ReadFile(filepath.Join(s.Dir, "r", "kept.md")); err != nil || string(b) != "v1" {
		t.Fatalf("existing file not restored: %q, %v", b, err)
	}
	if dirty, err := s.Dirty(t.Context()); err != nil || dirty {
		t.Fatalf("clone dirty after failed commits: %v, %v", dirty, err)
	}
}

func TestStoreCommitFailureFirstCommit(t *testing.T) {
	remote := bareRemote(t)
	s := Store{Dir: filepath.Join(t.TempDir(), "s"), URL: remote}
	if err := s.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	failCommits(t, s.Dir)
	if err := s.Commit(t.Context(), "x.md", []byte("x"), "add x"); err == nil {
		t.Fatal("want commit error")
	}
	if dirty, err := s.Dirty(t.Context()); err != nil || dirty {
		t.Fatalf("clone dirty after failed first commit: %v, %v", dirty, err)
	}
}

func TestStoreLock(t *testing.T) {
	s := Store{Dir: filepath.Join(t.TempDir(), "a", "store")}
	unlock, err := s.Lock(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Dir + ".lock"); err != nil {
		t.Fatalf("lock file not next to the clone: %v", err)
	}
	if _, err := s.Lock(t.Context(), 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("second lock: %v, want ErrBusy", err)
	}
	start := time.Now()
	if _, err := s.Lock(t.Context(), 150*time.Millisecond); !errors.Is(err, ErrBusy) || time.Since(start) < 150*time.Millisecond {
		t.Fatalf("waited lock: %v after %s, want ErrBusy after the wait", err, time.Since(start))
	}
	time.AfterFunc(100*time.Millisecond, unlock)
	unlock2, err := s.Lock(t.Context(), 5*time.Second)
	if err != nil {
		t.Fatalf("lock after release: %v", err)
	}
	unlock2()
	if _, err := os.Stat(s.Dir); !os.IsNotExist(err) {
		t.Fatalf("Lock created the clone directory: %v", err)
	}
}
