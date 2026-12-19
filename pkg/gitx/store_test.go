package gitx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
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
