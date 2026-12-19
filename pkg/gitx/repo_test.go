package gitx

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := Run(t.Context(), dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// fakeUpstream builds an upstream with master, a PR branch forked from it and
// refs/pull/7/head pointing at the PR head, and a base-only commit after the fork.
func fakeUpstream(t *testing.T) (PRRef, RepoCache) {
	t.Helper()
	gitEnv(t)
	up := t.TempDir()
	mustGit(t, up, "init", "--quiet", "--initial-branch=master")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(up, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.txt", "base\n")
	mustGit(t, up, "add", ".")
	mustGit(t, up, "commit", "--quiet", "-m", "base")
	mustGit(t, up, "checkout", "--quiet", "-b", "feature")
	write("b.txt", "pr-added-line\n")
	mustGit(t, up, "add", ".")
	mustGit(t, up, "commit", "--quiet", "-m", "pr")
	head := mustGit(t, up, "rev-parse", "HEAD")
	mustGit(t, up, "update-ref", "refs/pull/7/head", head)
	mustGit(t, up, "checkout", "--quiet", "master")
	write("c.txt", "base-only-change\n")
	mustGit(t, up, "add", ".")
	mustGit(t, up, "commit", "--quiet", "-m", "later base")
	pr := PRRef{Host: "github.com", Owner: "o", Repo: "r", Number: 7, BaseRef: "master", HeadSHA: head, CloneURL: up}
	return pr, RepoCache{Root: t.TempDir()}
}

func TestPrepareDiffIgnoresUserConfig(t *testing.T) {
	pr, c := fakeUpstream(t)
	dir := t.TempDir()
	ext := filepath.Join(dir, "ext-diff")
	if err := os.WriteFile(ext, []byte("#!/bin/sh\necho EXTERNAL\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(global, []byte("[diff]\n\texternal = "+ext+"\n[color]\n\tdiff = always\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	diff, err := c.Prepare(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(diff, "EXTERNAL") || strings.Contains(diff, "\x1b[") || !strings.Contains(diff, "\n+pr-added-line") {
		t.Errorf("diff shaped by user config:\n%q", diff)
	}
}

func TestPrepareDiff(t *testing.T) {
	pr, c := fakeUpstream(t)
	diff, err := c.Prepare(t.Context(), pr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff, "+pr-added-line") {
		t.Errorf("diff missing PR line:\n%s", diff)
	}
	if strings.Contains(diff, "base-only-change") {
		t.Errorf("diff contains base-only change:\n%s", diff)
	}
	if _, err := c.Prepare(t.Context(), pr); err != nil {
		t.Fatalf("second Prepare: %v", err)
	}
}

func TestPrepareHeadMoved(t *testing.T) {
	pr, c := fakeUpstream(t)
	pr.HeadSHA = strings.Repeat("0", 40)
	_, err := c.Prepare(t.Context(), pr)
	if err == nil || !strings.Contains(err.Error(), "run again") {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareRejectsBadComponents(t *testing.T) {
	pr, c := fakeUpstream(t)
	for _, bad := range []string{"", "..", "a/b", "."} {
		p := pr
		p.Owner = bad
		if _, err := c.Prepare(t.Context(), p); err == nil {
			t.Errorf("owner %q accepted", bad)
		}
	}
}

func TestThrowaway(t *testing.T) {
	pr, c := fakeUpstream(t)
	if _, err := c.Prepare(t.Context(), pr); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	dir, cleanup, err := c.Throwaway(t.Context(), pr, parent)
	if err != nil {
		t.Fatal(err)
	}
	branches := mustGit(t, dir, "branch", "--format=%(refname:short)")
	if !strings.Contains(branches, "master") || !strings.Contains(branches, "pr") {
		t.Errorf("branches: %q", branches)
	}
	if got := mustGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "pr" {
		t.Errorf("HEAD = %q", got)
	}
	if got := mustGit(t, dir, "rev-parse", "HEAD"); got != pr.HeadSHA {
		t.Errorf("HEAD sha = %q", got)
	}
	if got := mustGit(t, dir, "remote"); got != "" {
		t.Errorf("remotes: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Errorf("alternates present: %v", err)
	}
	if mustGit(t, dir, "diff", "master...pr") == "" {
		t.Error("empty diff master...pr")
	}
	cacheBefore := mustGit(t, c.repoDir(pr), "for-each-ref")
	if err := os.WriteFile(filepath.Join(dir, "scratch.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "--quiet", "-m", "scratch")
	if after := mustGit(t, c.repoDir(pr), "for-each-ref"); after != cacheBefore {
		t.Errorf("cache changed:\n%s\n->\n%s", cacheBefore, after)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir remains: %v", err)
	}
}

func TestThrowawayCleanupOnCancel(t *testing.T) {
	pr, c := fakeUpstream(t)
	if _, err := c.Prepare(t.Context(), pr); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := c.Throwaway(ctx, pr, parent); err == nil {
		t.Fatal("expected error")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("leftovers: %v, %v", entries, err)
	}
}

func TestThrowawayCleanupOnFailure(t *testing.T) {
	pr, c := fakeUpstream(t) // cache never prepared, so the clone step fails after the directory exists
	parent := t.TempDir()
	if _, _, err := c.Throwaway(t.Context(), pr, parent); err == nil {
		t.Fatal("expected error")
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("leftovers: %v, %v", entries, err)
	}
}
