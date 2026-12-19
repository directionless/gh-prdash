package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Store is a managed clone of the review store repository.
type Store struct{ Dir, URL string }

// DefaultStoreDir is $XDG_CACHE_HOME/prdash/store, else ~/.cache/prdash/store.
func DefaultStoreDir() (string, error) {
	if x := os.Getenv("XDG_CACHE_HOME"); x != "" {
		return filepath.Join(x, "prdash", "store"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".cache", "prdash", "store"), nil
}

// Sync clones the store if missing, else refuses if dirty, else pulls --ff-only.
func (s Store) Sync(ctx context.Context) error {
	if _, err := os.Stat(s.Dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(s.Dir), 0o750); err != nil {
			return fmt.Errorf("create store parent directory: %w", err)
		}
		if _, err := Run(ctx, "", "clone", s.URL, s.Dir); err != nil {
			return fmt.Errorf("clone review store: %w", err)
		}
		return nil
	} else if err != nil {
		return fmt.Errorf("stat store directory %s: %w", s.Dir, err)
	}
	if _, err := Run(ctx, s.Dir, "rev-parse", "--git-dir"); err != nil {
		return fmt.Errorf("store directory %s exists but is not a git repository: %w", s.Dir, err)
	}
	dirty, err := s.Dirty(ctx)
	if err != nil {
		return err
	}
	if dirty {
		return fmt.Errorf("store clone %s has uncommitted changes; prdash won't commit or discard changes there", s.Dir)
	}
	heads, err := Run(ctx, s.Dir, "ls-remote", "--heads", "origin")
	if err != nil {
		return fmt.Errorf("list store remote: %w", err)
	}
	if heads == "" {
		return nil // empty remote: nothing to pull yet
	}
	if _, err := Run(ctx, s.Dir, "pull", "--ff-only"); err != nil {
		return fmt.Errorf("update store clone: %w", err)
	}
	return nil
}

// Dirty reports whether the clone has uncommitted or untracked changes.
func (s Store) Dirty(ctx context.Context) (bool, error) {
	out, err := Run(ctx, s.Dir, "status", "--porcelain")
	if err != nil {
		return false, fmt.Errorf("check store clone status: %w", err)
	}
	return out != "", nil
}

// Commit writes data to rel (a slash path inside the clone) and commits only that path.
func (s Store) Commit(ctx context.Context, rel string, data []byte, msg string) error {
	clean := path.Clean(rel)
	if rel == "" || path.IsAbs(rel) || filepath.IsAbs(rel) || clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return fmt.Errorf("invalid store path %q", rel)
	}
	full := filepath.Join(s.Dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("create directory for %s: %w", clean, err)
	}
	if err := os.WriteFile(full, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", clean, err)
	}
	if _, err := Run(ctx, s.Dir, "add", "--", clean); err != nil {
		return err
	}
	if _, err := Run(ctx, s.Dir, "commit", "-m", msg, "--", clean); err != nil {
		return err
	}
	return nil
}

// Push pushes HEAD to origin, setting the upstream.
func (s Store) Push(ctx context.Context) error {
	if _, err := Run(ctx, s.Dir, "push", "-u", "origin", "HEAD"); err != nil {
		return fmt.Errorf("push review store: %w", err)
	}
	return nil
}

// Root is the clone's directory.
func (s Store) Root() string { return s.Dir }
