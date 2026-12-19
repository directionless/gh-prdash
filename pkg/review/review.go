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
		Sync(ctx context.Context) error
		Commit(ctx context.Context, rel string, data []byte, msg string) error
		Push(ctx context.Context) error
		Root() string // the clone's directory
	}
	Exec engine.Exec
	Now  func() time.Time
	Out  io.Writer // one line per pair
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
// push (the commits are kept locally).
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

	meta, err := d.FetchPR(ctx, key.Owner, key.Repo, key.Number)
	if err != nil {
		return nil, fmt.Errorf("fetch %s/%s#%d: %w", key.Owner, key.Repo, key.Number, err)
	}
	if meta.State != "OPEN" {
		return nil, fmt.Errorf("%s/%s#%d is %s, not open", key.Owner, key.Repo, key.Number, meta.State)
	}
	if err := d.Store.Sync(ctx); err != nil {
		return nil, fmt.Errorf("sync review store: %w", err)
	}
	ref := gitx.PRRef{
		Host: key.Host, Owner: key.Owner, Repo: key.Repo, Number: key.Number,
		BaseRef: meta.BaseRef, HeadSHA: meta.HeadSHA,
		CloneURL: fmt.Sprintf("https://%s/%s/%s.git", key.Host, key.Owner, key.Repo),
	}
	diff, err := d.Repos.Prepare(ctx, ref)
	if err != nil {
		return nil, fmt.Errorf("prepare repo: %w", err)
	}
	parent, err := os.MkdirTemp("", "prdash-review-*")
	if err != nil {
		return nil, fmt.Errorf("create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(parent) }()

	var results []Result
	committed := 0
	for _, p := range ps {
		for _, e := range es {
			if ctx.Err() != nil {
				return results, fmt.Errorf("review stopped: %w", ctx.Err())
			}
			r := runPair(ctx, d, key, meta, ref, diff, parent, p, e, o)
			if r.Status == StatusDone {
				committed++
			}
			results = append(results, r)
			line(d, r, meta.HeadSHA)
		}
	}
	if committed == 0 {
		return results, nil
	}
	if err := d.Store.Push(ctx); err != nil {
		return results, fmt.Errorf("push review store (the reviews are committed locally and the next run will push them): %w", err)
	}
	return results, nil
}

func line(d Deps, r Result, head string) {
	if d.Out == nil {
		return
	}
	pair := r.Engine + "·" + r.Persona
	switch r.Status {
	case StatusSkipped:
		_, _ = fmt.Fprintf(d.Out, "%s: skipped (already reviewed at %s)\n", pair, shortSHA(head))
	case StatusFailed:
		_, _ = fmt.Fprintf(d.Out, "%s: failed: %v\n", pair, r.Err)
	default:
		_, _ = fmt.Fprintf(d.Out, "%s: %s — %s\n", pair, r.Verdict, r.Summary)
	}
}

func runPair(ctx context.Context, d Deps, key reviews.PRKey, meta github.PRMeta, ref gitx.PRRef, diff, parent string, p persona.Persona, e engine.Engine, o Options) Result {
	res := Result{Engine: e.Name, Persona: p.Name}
	fail := func(err error) Result {
		res.Status, res.Err = StatusFailed, err
		return res
	}
	rel := reviews.Path(key, e.Name, p.Name, meta.HeadSHA)
	if !o.Force {
		if _, err := os.Stat(filepath.Join(d.Store.Root(), filepath.FromSlash(rel))); err == nil {
			res.Status = StatusSkipped
			return res
		} else if !errors.Is(err, os.ErrNotExist) {
			return fail(fmt.Errorf("check for existing review: %w", err))
		}
	}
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
	out, err := e.Run(rctx, d.Exec, req)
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
	if err := d.Store.Commit(ctx, rel, rev.Marshal(), msg); err != nil {
		return fail(fmt.Errorf("commit review: %w", err))
	}
	res.Status, res.Verdict, res.Summary = StatusDone, v, summary
	return res
}
