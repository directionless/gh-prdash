package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Store is a managed clone of the review store repository.
type Store struct{ Dir, URL string }

// ErrBusy means another prdash process holds the store lock.
var ErrBusy = errors.New("store busy")

// lockPoll is how often Lock retries a held lock.
const lockPoll = 100 * time.Millisecond

// Lock takes the store's advisory lock, shared by review and serve: a file
// next to the clone (Dir + ".lock"), so git never sees it. It waits up to
// wait for a held lock (0: try once), then fails with ErrBusy. unlock
// releases it.
func (s Store) Lock(ctx context.Context, wait time.Duration) (unlock func(), err error) {
	if err := os.MkdirAll(filepath.Dir(s.Dir), 0o750); err != nil {
		return nil, fmt.Errorf("create store parent directory: %w", err)
	}
	name := s.Dir + ".lock"
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open store lock: %w", err)
	}
	fd := int(f.Fd())
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = f.Close() }, nil // closing releases the lock
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", name, err)
		}
		if !time.Now().Before(deadline) {
			_ = f.Close()
			return nil, fmt.Errorf("%w: another prdash is using %s", ErrBusy, s.Dir)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(lockPoll):
		}
	}
}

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
	if err := s.checkTopLevel(ctx); err != nil {
		return err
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

// checkTopLevel makes sure Dir is the top of its own repository, not a plain
// folder inside another one (dotfiles in ~, say), whose files prdash would
// otherwise commit to.
func (s Store) checkTopLevel(ctx context.Context) error {
	top, err := Run(ctx, s.Dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return fmt.Errorf("store directory %s exists but is not a git repository: %w", s.Dir, err)
	}
	want, err := filepath.EvalSymlinks(s.Dir)
	if err != nil {
		return fmt.Errorf("resolve store directory %s: %w", s.Dir, err)
	}
	got, err := filepath.EvalSymlinks(top)
	if err != nil {
		return fmt.Errorf("resolve store directory %s: %w", s.Dir, err)
	}
	if got != want {
		return fmt.Errorf("store directory %s is not a clone of its own: it is inside the git repository %s", s.Dir, top)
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

// Commit writes data to rel (a slash path inside the clone) and commits only
// that path. When that fails, the write is undone (unstaged, and the file
// removed or restored), so a failed commit doesn't leave the clone dirty.
func (s Store) Commit(ctx context.Context, rel string, data []byte, msg string) error {
	clean := path.Clean(rel)
	if rel == "" || path.IsAbs(rel) || filepath.IsAbs(rel) || clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
		return fmt.Errorf("invalid store path %q", rel)
	}
	full := filepath.Join(s.Dir, filepath.FromSlash(clean))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return fmt.Errorf("create directory for %s: %w", clean, err)
	}
	_, statErr := os.Lstat(full)
	existed := statErr == nil
	err := func() error {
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
	}()
	if err != nil {
		s.undoWrite(ctx, clean, full, existed)
	}
	return err
}

// undoWrite puts rel back as it was before Commit wrote it, best effort, on
// a fresh context so a cancelled run still cleans up.
func (s Store) undoWrite(ctx context.Context, rel, full string, existed bool) {
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, _ = Run(uctx, s.Dir, "reset", "-q", "--", rel)
	if existed {
		_, _ = Run(uctx, s.Dir, "checkout", "--", rel)
		return
	}
	_ = os.Remove(full)
}

// Push pushes HEAD to origin, setting the upstream.
func (s Store) Push(ctx context.Context) error {
	if _, err := Run(ctx, s.Dir, "push", "-u", "origin", "HEAD"); err != nil {
		return fmt.Errorf("push review store: %w", err)
	}
	return nil
}

// Ahead counts the commits that Push would send: those past the upstream, or
// every commit when the branch has no upstream yet (never pushed). An empty
// clone is 0 ahead.
func (s Store) Ahead(ctx context.Context) (int, error) {
	if _, err := Run(ctx, s.Dir, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return 0, nil // no commits yet
	}
	rng := "@{upstream}..HEAD"
	if _, err := Run(ctx, s.Dir, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{upstream}"); err != nil {
		rng = "HEAD" // no upstream: never pushed
	}
	out, err := Run(ctx, s.Dir, "rev-list", "--count", rng)
	if err != nil {
		return 0, fmt.Errorf("count unpushed store commits: %w", err)
	}
	n, err := strconv.Atoi(out)
	if err != nil {
		return 0, fmt.Errorf("count unpushed store commits: %q: %w", out, err)
	}
	return n, nil
}

// Root is the clone's directory.
func (s Store) Root() string { return s.Dir }
