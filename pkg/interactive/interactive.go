package interactive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/directionless/gh-prdash/pkg/engine"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// Deps are what Run needs from outside.
type Deps struct {
	FetchPR func(ctx context.Context, owner, name string, n int) (github.PRMeta, error)
	Repos   interface {
		Prepare(ctx context.Context, pr gitx.PRRef) (string, error)
		Throwaway(ctx context.Context, pr gitx.PRRef, parent string) (string, func(), error)
	}
	Store interface {
		// Lock takes the lock shared with the dashboard, waiting up to wait.
		Lock(ctx context.Context, wait time.Duration) (unlock func(), err error)
		Sync(ctx context.Context) error
		Root() string
	}
	Git     func(ctx context.Context, dir string, args ...string) (string, error) // gitx.Run
	Session func(ctx context.Context, s engine.Session) error                     // Engine.RunInteractive, bound by the caller
	Out     io.Writer                                                             // instructions
	Warn    io.Writer                                                             // progress and warnings
}

// Options tune a Run.
type Options struct {
	Model  string // already resolved
	Base   bool   // start on the base branch instead of the PR's head
	Broker engine.Broker
}

func warnf(d Deps, format string, args ...any) {
	if d.Warn != nil {
		_, _ = fmt.Fprintf(d.Warn, format+"\n", args...)
	}
}

// Run sets up and runs one interactive session on a PR, then lists what it
// left in the out directory and prints how to apply it. The session's error
// is returned along with the output; the temp directory is kept.
func Run(ctx context.Context, d Deps, key reviews.PRKey, o Options) (Output, error) {
	meta, err := d.FetchPR(ctx, key.Owner, key.Repo, key.Number)
	if err != nil {
		return Output{}, fmt.Errorf("fetch: %w", err)
	}
	ref := gitx.PRRef{
		Host: key.Host, Owner: key.Owner, Repo: key.Repo, Number: key.Number,
		BaseRef: meta.BaseRef, HeadSHA: meta.HeadSHA,
		CloneURL: fmt.Sprintf("https://%s/%s/%s.git", key.Host, key.Owner, key.Repo),
	}

	revs, err := storedReviews(ctx, d, key)
	if err != nil {
		return Output{}, err
	}

	tmp, err := os.MkdirTemp("", "prdash-interactive-*")
	if err != nil {
		return Output{}, fmt.Errorf("create temp directory: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()

	warnf(d, "fetching %s/%s at %.8s (the first run clones the whole repo)", key.Owner, key.Repo, meta.HeadSHA)
	diff, err := d.Repos.Prepare(ctx, ref)
	if err != nil {
		return Output{}, fmt.Errorf("prepare repo: %w", err)
	}
	clone, cleanup, err := d.Repos.Throwaway(ctx, ref, tmp)
	if err != nil {
		return Output{}, fmt.Errorf("clone: %w", err)
	}
	defer cleanup()

	// All git on the clone happens here, before the container starts.
	baseStart, err := d.Git(ctx, clone, "rev-parse", "--verify", "refs/heads/"+meta.BaseRef)
	if err != nil {
		return Output{}, fmt.Errorf("resolve base: %w", err)
	}
	baseStart = strings.TrimSpace(baseStart)
	// The user's git identity, so the exported patches are theirs.
	// Missing is fine: the engine falls back to a placeholder.
	gitName, _ := d.Git(ctx, tmp, "config", "--get", "user.name")
	gitEmail, _ := d.Git(ctx, tmp, "config", "--get", "user.email")
	prStart, err := d.Git(ctx, clone, "rev-parse", "--verify", "refs/heads/pr")
	if err != nil {
		return Output{}, fmt.Errorf("resolve pr: %w", err)
	}
	prStart = strings.TrimSpace(prStart)
	branch := "pr"
	if o.Base {
		if _, err := d.Git(ctx, clone, "checkout", "--quiet", meta.BaseRef); err != nil {
			return Output{}, fmt.Errorf("check out %s: %w", meta.BaseRef, err)
		}
		branch = meta.BaseRef
	}

	ctxDir := filepath.Join(tmp, "context")
	if err := WriteContext(ctxDir, key, meta, diff, revs); err != nil {
		return Output{}, fmt.Errorf("write context: %w", err)
	}
	outDir := filepath.Join(tmp, "out")
	if err := os.Mkdir(outDir, 0o777); err != nil {
		return Output{}, err
	}
	// The container user is a different uid, and Mkdir is subject to the umask.
	if err := os.Chmod(outDir, 0o777); err != nil {
		return Output{}, err
	}
	ok = true // from here the temp directory holds the session's work

	serr := d.Session(ctx, engine.Session{
		Prompt:     BuildPrompt(meta, branch, revs),
		Model:      o.Model,
		WorkDir:    clone,
		ContextDir: ctxDir,
		OutDir:     outDir,
		BaseStart:  baseStart,
		PRStart:    prStart,
		GitName:    strings.TrimSpace(gitName),
		GitEmail:   strings.TrimSpace(gitEmail),
		Broker:     o.Broker,
	})

	cleanup()
	if ctx.Err() != nil {
		// Cancelled: the container may still be writing to out, so
		// leave it as it is.
		warnf(d, "interactive: cancelled; whatever the session exported is in %s, unchecked", outDir)
		return Output{Dir: outDir}, serr
	}
	out, lerr := ListOut(outDir)
	out.ResetAuthor = engine.IsPlaceholderIdentity(strings.TrimSpace(gitName), strings.TrimSpace(gitEmail))
	if lerr == nil && len(out.Branches) == 0 && !out.Uncommitted {
		// Nothing to apply: the temp directory only holds a copy of the
		// PR's diff and private reviews, so don't leave it behind.
		if err := os.RemoveAll(tmp); err != nil {
			warnf(d, "interactive: could not delete %s: %v", tmp, err)
		}
	}
	if d.Out != nil {
		PrintInstructions(d.Out, out, meta)
	}
	if lerr != nil {
		warnf(d, "list %s: %v", outDir, lerr)
	}
	// The harness ran and exited non-zero: its work is above, so that is
	// a warning, not a failure.
	var he *engine.HarnessExitError
	if errors.As(serr, &he) {
		warnf(d, "interactive: warning: %v", serr)
		serr = nil
	}
	return out, errors.Join(serr, lerr)
}

// storedReviews syncs the store (a failure only warns) and returns the PR's
// reviews, oldest first.
func storedReviews(ctx context.Context, d Deps, key reviews.PRKey) ([]reviews.Review, error) {
	unlock, err := d.Store.Lock(ctx, 30*time.Second)
	if err != nil {
		return nil, fmt.Errorf("lock review store: %w", err)
	}
	defer unlock()
	if err := d.Store.Sync(ctx); err != nil {
		warnf(d, "warning: could not sync the review store, using what is stored: %v", err)
	}
	tree, errs := reviews.ReadTree(d.Store.Root())
	for _, e := range errs {
		warnf(d, "warning: review store: %v", e)
	}
	revs := slices.Clone(tree[key])
	slices.SortStableFunc(revs, func(a, b reviews.Review) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return revs, nil
}
