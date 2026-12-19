package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// RepoCache is a set of bare clones, one per repository, under Root.
type RepoCache struct{ Root string }

// DefaultRepoCache is $XDG_CACHE_HOME/prdash/repos, else ~/.cache/prdash/repos.
func DefaultRepoCache() (RepoCache, error) {
	if x := os.Getenv("XDG_CACHE_HOME"); x != "" {
		return RepoCache{Root: filepath.Join(x, "prdash", "repos")}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return RepoCache{}, fmt.Errorf("find home directory: %w", err)
	}
	return RepoCache{Root: filepath.Join(home, ".cache", "prdash", "repos")}, nil
}

// PRRef identifies a pull request and the commit that was read.
type PRRef struct {
	Host, Owner, Repo string
	Number            int
	BaseRef           string // e.g. "master"
	HeadSHA           string
	CloneURL          string // https://<host>/<owner>/<repo>.git
}

func validComponent(name, v string) error {
	if v == "" || v == "." || v == ".." || strings.ContainsAny(v, `/\`) || strings.ContainsRune(v, 0) {
		return fmt.Errorf("invalid %s %q", name, v)
	}
	return nil
}

func (pr PRRef) validate() error {
	for _, f := range []struct{ name, v string }{{"host", pr.Host}, {"owner", pr.Owner}, {"repo", pr.Repo}} {
		if err := validComponent(f.name, f.v); err != nil {
			return err
		}
	}
	if pr.BaseRef == "" || strings.HasPrefix(pr.BaseRef, "-") {
		return fmt.Errorf("invalid base ref %q", pr.BaseRef)
	}
	if pr.HeadSHA == "" || strings.HasPrefix(pr.HeadSHA, "-") {
		return fmt.Errorf("invalid head sha %q", pr.HeadSHA)
	}
	if pr.CloneURL == "" || strings.HasPrefix(pr.CloneURL, "-") {
		return fmt.Errorf("invalid clone URL %q", pr.CloneURL)
	}
	if pr.Number <= 0 {
		return fmt.Errorf("invalid pull request number %d", pr.Number)
	}
	return nil
}

func (c RepoCache) repoDir(pr PRRef) string {
	return filepath.Join(c.Root, pr.Host, pr.Owner, pr.Repo+".git")
}

func prRefName(n int) string { return fmt.Sprintf("refs/prdash/pr/%d", n) }

// Prepare makes sure the cache has the base branch and the PR head and
// returns the diff from their merge base.
func (c RepoCache) Prepare(ctx context.Context, pr PRRef) (string, error) {
	if err := pr.validate(); err != nil {
		return "", err
	}
	dir := c.repoDir(pr)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return "", fmt.Errorf("create repo cache %s: %w", dir, err)
		}
		if _, err := Run(ctx, dir, "init", "--bare", "--quiet"); err != nil {
			_ = os.RemoveAll(dir)
			return "", fmt.Errorf("init repo cache: %w", err)
		}
	} else if err != nil {
		return "", fmt.Errorf("stat repo cache %s: %w", dir, err)
	}
	ref := prRefName(pr.Number)
	if _, err := Run(ctx, dir, "fetch", "--quiet", "--no-tags", pr.CloneURL,
		"+refs/heads/"+pr.BaseRef+":refs/heads/"+pr.BaseRef,
		fmt.Sprintf("+refs/pull/%d/head:%s", pr.Number, ref)); err != nil {
		return "", fmt.Errorf("fetch %s/%s#%d: %w", pr.Owner, pr.Repo, pr.Number, err)
	}
	got, err := Run(ctx, dir, "rev-parse", "--verify", ref)
	if err != nil {
		return "", err
	}
	if got != pr.HeadSHA {
		return "", fmt.Errorf("PR head changed since it was read; run again (read %s, now %s)", pr.HeadSHA, got)
	}
	base, err := Run(ctx, dir, "merge-base", "refs/heads/"+pr.BaseRef, pr.HeadSHA)
	if err != nil {
		return "", fmt.Errorf("find merge base: %w", err)
	}
	// The user's diff.external, textconv drivers and color settings must not
	// change the diff the engine reads.
	diff, err := Run(ctx, dir, "diff", "--no-ext-diff", "--no-textconv", "--no-color", base, pr.HeadSHA)
	if err != nil {
		return "", fmt.Errorf("diff PR: %w", err)
	}
	return diff, nil
}

// Throwaway makes a full, independent clone with local branches <BaseRef>
// and "pr" (checked out, at HeadSHA) and no remotes. cleanup removes it.
func (c RepoCache) Throwaway(ctx context.Context, pr PRRef, parent string) (string, func(), error) {
	if err := pr.validate(); err != nil {
		return "", nil, err
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp(parent, "pr-*")
	if err != nil {
		return "", nil, fmt.Errorf("create throwaway directory: %w", err)
	}
	fail := func(err error) (string, func(), error) {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	steps := [][]string{
		{"clone", "--quiet", "--no-hardlinks", "--branch", pr.BaseRef, c.repoDir(pr), dir},
		{"fetch", "--quiet", "origin", prRefName(pr.Number) + ":refs/heads/pr"},
		{"checkout", "--quiet", "pr"},
		{"remote", "remove", "origin"},
	}
	for _, args := range steps {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		if _, err := Run(ctx, dir, args...); err != nil {
			return fail(fmt.Errorf("prepare throwaway clone: %w", err))
		}
	}
	return dir, func() { _ = os.RemoveAll(dir) }, nil
}
