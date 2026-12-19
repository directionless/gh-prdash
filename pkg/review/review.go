package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/directionless/gh-prdash/pkg/engine"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/persona"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// Deps are the collaborators of Run; tests replace them.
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
		Commit(ctx context.Context, rel string, data []byte, msg string) error
		Push(ctx context.Context) error
		Ahead(ctx context.Context) (int, error) // commits Push would send
		Root() string                           // the clone's directory
	}
	Exec engine.Exec
	Now  func() time.Time
	Out  io.Writer // one line per pair: the results

	// Progress gets status lines while the run works: each phase, each pair
	// starting and finishing, and a heartbeat while an engine runs. nil
	// means silent.
	Progress io.Writer
	// Heartbeat is how often a running engine is reported; 0 means 30s.
	Heartbeat time.Duration
}

const defaultHeartbeat = 30 * time.Second

// progress writes one status line to d.Progress.
func progress(d Deps, format string, args ...any) {
	if d.Progress != nil {
		_, _ = fmt.Fprintf(d.Progress, format+"\n", args...)
	}
}

// Options narrow and tune a Run.
type Options struct {
	Personas, Engines []string // empty = all
	Force             bool
	Timeout           time.Duration // per pair; 0 = none
}

// Result is the outcome of one engine and persona pair.
type Result struct {
	Engine, Persona string
	Status          string // done | skipped | failed
	Verdict         reviews.Verdict
	Summary         string
	Err             error
}

// Result statuses.
const (
	StatusDone    = "done"
	StatusSkipped = "skipped"
	StatusFailed  = "failed"
)

// storeLockWait is how long a run waits for the dashboard to release the
// store lock.
const storeLockWait = 30 * time.Second

// locked runs f holding the store lock.
func locked(ctx context.Context, d Deps, f func() error) error {
	unlock, err := d.Store.Lock(ctx, storeLockWait)
	if err != nil {
		return fmt.Errorf("lock review store: %w", err)
	}
	defer unlock()
	return f()
}

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

// selectNamed returns the items whose name is in names (all when names is
// empty), keeping their order; an unknown name is an error.
func selectNamed[T any](kind string, items []T, names []string, name func(T) string) ([]T, error) {
	if len(names) == 0 {
		return slices.Clone(items), nil
	}
	for _, n := range names {
		if !slices.ContainsFunc(items, func(t T) bool { return name(t) == n }) {
			return nil, fmt.Errorf("unknown %s %q", kind, n)
		}
	}
	var out []T
	for _, it := range items {
		if slices.Contains(names, name(it)) {
			out = append(out, it)
		}
	}
	return out, nil
}

// Run reviews one PR with every selected persona and engine pair, one at a
// time. A failed pair is recorded in the results and doesn't stop the rest;
// the returned error is for problems that stop the whole run, or a failed
// push (the commits are kept locally). Pairs already reviewed at the head
// are skipped (unless o.Force); when every pair is, nothing is fetched. Any
// unpushed commits, this run's or an earlier one's, are pushed at the end.
func Run(ctx context.Context, d Deps, key reviews.PRKey, personas []persona.Persona, engines []engine.Engine, o Options) ([]Result, error) {
	ps, err := selectNamed("persona", personas, o.Personas, func(p persona.Persona) string { return p.Name })
	if err != nil {
		return nil, err
	}
	es, err := selectNamed("engine", engines, o.Engines, func(e engine.Engine) string { return e.Name })
	if err != nil {
		return nil, err
	}
	slices.SortFunc(ps, func(a, b persona.Persona) int { return cmp.Compare(a.Name, b.Name) })

	progress(d, "fetching %s/%s#%d", key.Owner, key.Repo, key.Number)
	meta, err := d.FetchPR(ctx, key.Owner, key.Repo, key.Number)
	if err != nil {
		return nil, fmt.Errorf("fetch %s/%s#%d: %w", key.Owner, key.Repo, key.Number, err)
	}
	if meta.State != "OPEN" {
		return nil, fmt.Errorf("%s/%s#%d is %s, not open", key.Owner, key.Repo, key.Number, meta.State)
	}
	// Decide every pair before any work, so a run with nothing to review
	// fetches nothing.
	type pair struct {
		p    persona.Persona
		e    engine.Engine
		done *Result // already decided: skipped, or failed the check
	}
	var pairs []pair
	work := false
	progress(d, "syncing review store")
	err = locked(ctx, d, func() error {
		if err := d.Store.Sync(ctx); err != nil {
			return fmt.Errorf("sync review store: %w", err)
		}
		for _, p := range ps {
			for _, e := range es {
				r := existing(d, key, meta.HeadSHA, p, e, o.Force)
				pairs = append(pairs, pair{p: p, e: e, done: r})
				if r == nil {
					work = true
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	ref := gitx.PRRef{
		Host: key.Host, Owner: key.Owner, Repo: key.Repo, Number: key.Number,
		BaseRef: meta.BaseRef, HeadSHA: meta.HeadSHA,
		CloneURL: fmt.Sprintf("https://%s/%s/%s.git", key.Host, key.Owner, key.Repo),
	}
	var diff, parent string
	if work {
		progress(d, "fetching %s/%s at %s (the first run clones the whole repo)", key.Owner, key.Repo, shortSHA(meta.HeadSHA))
		if diff, err = d.Repos.Prepare(ctx, ref); err != nil {
			return nil, fmt.Errorf("prepare repo: %w", err)
		}
		if parent, err = os.MkdirTemp("", "prdash-review-*"); err != nil {
			return nil, fmt.Errorf("create temp directory: %w", err)
		}
		defer func() { _ = os.RemoveAll(parent) }()
	}
	todo := 0
	for _, pr := range pairs {
		if pr.done == nil {
			todo++
		}
	}
	var results []Result
	n := 0
	for _, pr := range pairs {
		if ctx.Err() != nil {
			return results, stopped(ctx, d)
		}
		r := pr.done
		if r == nil {
			n++
			tag := fmt.Sprintf("[%d/%d] %s·%s", n, todo, pr.e.Name, pr.p.Name)
			res := runPair(ctx, d, tag, key, meta, ref, diff, parent, pr.p, pr.e, o)
			r = &res
		}
		results = append(results, *r)
		line(d, *r, meta.HeadSHA)
	}
	if ctx.Err() != nil {
		return results, stopped(ctx, d)
	}
	if err := pushAhead(ctx, d); err != nil {
		return results, err
	}
	return results, nil
}

// existing returns the pair's result when it needs no run: skipped because
// a review of this head exists (unless force), or failed because that
// couldn't be checked. It returns nil when the pair should run.
func existing(d Deps, key reviews.PRKey, head string, p persona.Persona, e engine.Engine, force bool) *Result {
	if force {
		return nil
	}
	rel := reviews.Path(key, e.Name, p.Name, head)
	_, err := os.Stat(filepath.Join(d.Store.Root(), filepath.FromSlash(rel)))
	switch {
	case err == nil:
		return &Result{Engine: e.Name, Persona: p.Name, Status: StatusSkipped}
	case errors.Is(err, os.ErrNotExist):
		return nil
	default:
		return &Result{Engine: e.Name, Persona: p.Name, Status: StatusFailed, Err: fmt.Errorf("check for existing review: %w", err)}
	}
}

// pushAhead pushes when the clone has commits the remote lacks: this run's,
// or ones an earlier run committed but failed to push.
func pushAhead(ctx context.Context, d Deps) error {
	return locked(ctx, d, func() error {
		n, err := d.Store.Ahead(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		progress(d, "pushing %d review commit(s)", n)
		if err := d.Store.Push(ctx); err != nil {
			return fmt.Errorf("push review store (the reviews are committed locally and the next run will push them): %w", err)
		}
		return nil
	})
}

// stopped is the error for a run whose context ended. Commits are not
// pushed then; the error says so when there are any.
func stopped(ctx context.Context, d Deps) error {
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if n, err := d.Store.Ahead(actx); err == nil && n > 0 {
		return fmt.Errorf("review stopped (%d unpushed review commit(s) are kept locally and the next run pushes them): %w", n, ctx.Err())
	}
	return fmt.Errorf("review stopped: %w", ctx.Err())
}

// line prints one pair's outcome. Engine output (summaries, stderr in
// errors) is untrusted, so control characters are stripped.
func line(d Deps, r Result, head string) {
	if d.Out == nil {
		return
	}
	pair := r.Engine + "·" + r.Persona
	switch r.Status {
	case StatusSkipped:
		_, _ = fmt.Fprintf(d.Out, "%s: skipped (already reviewed at %s)\n", pair, shortSHA(head))
	case StatusFailed:
		_, _ = fmt.Fprintf(d.Out, "%s: failed: %s\n", pair, reviews.StripControl(r.Err.Error()))
	default:
		_, _ = fmt.Fprintf(d.Out, "%s: %s — %s\n", pair, r.Verdict, reviews.StripControl(r.Summary))
	}
}

func runPair(ctx context.Context, d Deps, tag string, key reviews.PRKey, meta github.PRMeta, ref gitx.PRRef, diff, parent string, p persona.Persona, e engine.Engine, o Options) Result {
	res := Result{Engine: e.Name, Persona: p.Name}
	fail := func(err error) Result {
		res.Status, res.Err = StatusFailed, err
		return res
	}
	rel := reviews.Path(key, e.Name, p.Name, meta.HeadSHA)
	prompt, truncated := BuildPrompt(meta, diff, p)
	req := engine.Request{Prompt: prompt, Context: p.Context}
	if p.Context == persona.ContextRepo {
		dir, cleanup, err := d.Repos.Throwaway(ctx, ref, parent)
		if err != nil {
			return fail(fmt.Errorf("make throwaway clone: %w", err))
		}
		defer cleanup()
		req.WorkDir = dir
	}
	rctx := ctx
	if o.Timeout > 0 {
		var cancel context.CancelFunc
		rctx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	progress(d, "%s: running (%s context, sandbox %s)", tag, p.Context, sandboxLabel(e))
	start := time.Now()
	stop := heartbeat(d, tag, start)
	out, err := e.Run(rctx, d.Exec, req)
	stop()
	progress(d, "%s: finished in %s", tag, time.Since(start).Round(time.Second))
	if err != nil {
		if errors.Is(rctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s: %w", o.Timeout, err)
		}
		return fail(err)
	}
	v, summary, details := reviews.ParseOutput(out)
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	rev := reviews.Review{
		Engine: e.Name, Persona: p.Name, PersonaRev: p.Rev, Model: e.Model,
		Truncated: truncated, HeadSHA: meta.HeadSHA, Verdict: v, Summary: summary,
		CreatedAt: now().UTC(), Details: details,
	}
	msg := fmt.Sprintf("review: %s/%s#%d %s·%s @%s", key.Owner, key.Repo, key.Number, e.Name, p.Name, shortSHA(meta.HeadSHA))
	if err := locked(ctx, d, func() error { return d.Store.Commit(ctx, rel, rev.Marshal(), msg) }); err != nil {
		return fail(fmt.Errorf("commit review: %w", err))
	}
	res.Status, res.Verdict, res.Summary = StatusDone, v, summary
	return res
}

// sandboxLabel names where an engine runs, for status lines.
func sandboxLabel(e engine.Engine) string {
	if e.Sandbox == "" {
		return "default"
	}
	return e.Sandbox
}

// heartbeat reports a running engine every d.Heartbeat until stop is called,
// so a long run is distinguishable from a hung one.
func heartbeat(d Deps, tag string, start time.Time) (stop func()) {
	if d.Progress == nil {
		return func() {}
	}
	every := d.Heartbeat
	if every <= 0 {
		every = defaultHeartbeat
	}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				progress(d, "%s: still running (%s)", tag, time.Since(start).Round(time.Second))
			}
		}
	}()
	return func() {
		close(done)
		<-finished
	}
}
