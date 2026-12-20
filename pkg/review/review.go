package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	// Broker, when set, gives engine containers placeholders for their
	// sign-in tokens.
	Broker engine.Broker
	Now    func() time.Time
	Out    io.Writer // one line per pair: the results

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
	Timeout           time.Duration // per review; 0 = none
}

// Result is the outcome of one PR and persona pair. A PR that couldn't be
// reviewed at all has one Result with no Persona.
type Result struct {
	Key             reviews.PRKey
	Engine, Persona string // Engine is "" when none ran
	Status          string // done | skipped | failed | not run
	Verdict         reviews.Verdict
	Summary         string
	Err             error
}

// Result statuses.
const (
	StatusDone    = "done"
	StatusSkipped = "skipped"
	StatusFailed  = "failed"
	StatusNotRun  = "not run" // left over when engines hit usage limits
)

// ErrUsageLimit is returned by Run when engines hit a usage limit or quota
// and reviews were left unrun because of it.
var ErrUsageLimit = errors.New("engine hit a usage limit")

// limitPhrases are how engines word a usage limit or quota, lowercased.
// claude -p prints "Claude AI usage limit reached|<epoch>" or "You've hit
// your limit · resets <time>".
var limitPhrases = []string{"usage limit", "hit your limit", "limit reached", "rate limit", "rate_limit", "quota"}

// usageLimit reports whether s reads like a usage limit message.
func usageLimit(s string) bool {
	s = strings.ToLower(s)
	return slices.ContainsFunc(limitPhrases, func(p string) bool { return strings.Contains(s, p) })
}

// storeLockWait is how long a run waits for the dashboard to release the
// store lock.
const storeLockWait = 30 * time.Second

func shortSHA(s string) string {
	if len(s) > 8 {
		return s[:8]
	}
	return s
}

func prName(k reviews.PRKey) string { return fmt.Sprintf("%s/%s#%d", k.Owner, k.Repo, k.Number) }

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

// prWork is one PR being reviewed.
type prWork struct {
	idx    int // position in the run's PR list, for ordering results
	key    reviews.PRKey
	meta   github.PRMeta
	ref    gitx.PRRef
	diff   string
	parent string // temp directory for throwaway clones; "" when none
	left   int    // units not finished yet (guarded by batch.mu)
}

// unit is one PR and persona pair: one review, run by one engine.
type unit struct {
	pr      *prWork
	p       persona.Persona
	engines []string // the engines that may run it, most preferred first
}

// batch is the shared state of a Run.
type batch struct {
	d       Deps
	o       Options
	engines []engine.Engine

	storeMu sync.Mutex // this process's store use; Store.Lock is between processes

	mu       sync.Mutex
	cond     *sync.Cond
	pending  []*unit
	inflight map[*unit]bool
	closed   bool             // every PR is queued
	limited  map[string]error // engines that hit a usage limit
	results  []Result
	queued   int
	started  int
}

// Run reviews each PR with every selected persona. Each PR and persona pair
// is one review, run by one engine: any selected engine the persona allows
// (all, unless its file lists engines), preferring the ones it lists
// first, or a random one when it lists none.
// An engine runs up to its Jobs reviews at once. PRs are fetched one at a
// time, in order, and their reviews queued as soon as each is ready.
//
// A pair already reviewed at the PR's head by one of its engines is skipped
// (unless o.Force); a PR with nothing to review is not fetched into the repo
// cache. A failed review or PR is in the results and doesn't stop the rest.
// When an engine hits a usage limit it gets no more reviews; the review
// goes back in the queue for another engine, and reviews no engine can take
// end as not run, with an error wrapping ErrUsageLimit.
//
// Each PR's reviews are pushed when its last one finishes, and anything
// still unpushed at the end. The returned error is for problems that stop
// the whole run, a failed final push (the commits are kept locally), or
// reviews left unrun by usage limits.
func Run(ctx context.Context, d Deps, keys []reviews.PRKey, personas []persona.Persona, engines []engine.Engine, o Options) ([]Result, error) {
	ps, err := selectNamed("persona", personas, o.Personas, func(p persona.Persona) string { return p.Name })
	if err != nil {
		return nil, err
	}
	es, err := selectNamed("engine", engines, o.Engines, func(e engine.Engine) string { return e.Name })
	if err != nil {
		return nil, err
	}
	if len(o.Engines) == 0 {
		// An engine with "jobs": 0 is off unless picked by name.
		es = slices.DeleteFunc(es, func(e engine.Engine) bool { return e.Off })
	}
	if len(es) == 0 {
		return nil, errors.New("every engine is off (\"jobs\": 0); pick one with -engine")
	}
	allowed, err := allowedEngines(ps, engines, es)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(ps, func(a, b persona.Persona) int { return cmp.Compare(a.Name, b.Name) })
	var runnable []persona.Persona
	for _, p := range ps {
		if len(allowed[p.Name]) == 0 {
			progress(d, "skipping persona %s: its engines (%s) are not selected", p.Name, strings.Join(p.Engines, ", "))
			continue
		}
		runnable = append(runnable, p)
	}

	d.Out = syncWriter(d.Out)
	d.Progress = syncWriter(d.Progress)
	b := &batch{d: d, o: o, engines: es, inflight: map[*unit]bool{}, limited: map[string]error{}}
	b.cond = sync.NewCond(&b.mu)
	stopWake := context.AfterFunc(ctx, func() {
		b.mu.Lock()
		b.cond.Broadcast()
		b.mu.Unlock()
	})
	defer stopWake()

	progress(d, "syncing review store")
	if err := b.locked(ctx, func() error { return d.Store.Sync(ctx) }); err != nil {
		return nil, fmt.Errorf("sync review store: %w", err)
	}

	var wg sync.WaitGroup
	for _, e := range es {
		for range max(e.Jobs, 1) {
			wg.Go(func() { b.worker(ctx, e) })
		}
	}
	var prs []*prWork
	defer func() {
		for _, pw := range prs {
			if pw.parent != "" {
				_ = os.RemoveAll(pw.parent)
			}
		}
	}()
	for i, key := range keys {
		if ctx.Err() != nil {
			break
		}
		if b.allLimited() {
			b.mu.Lock()
			b.add(Result{Key: key, Status: StatusNotRun}, "")
			b.mu.Unlock()
			continue
		}
		pw := &prWork{idx: i, key: key}
		prs = append(prs, pw)
		b.queuePR(ctx, pw, runnable, allowed)
	}
	b.mu.Lock()
	b.closed = true
	b.cond.Broadcast()
	b.mu.Unlock()
	wg.Wait()

	for _, u := range b.pending {
		b.add(Result{Key: u.pr.key, Persona: u.p.Name, Status: StatusNotRun}, "")
	}
	notRun := 0
	for _, r := range b.results {
		if r.Status == StatusNotRun {
			notRun++
		}
	}
	idx := map[reviews.PRKey]int{}
	for i, k := range keys {
		if _, ok := idx[k]; !ok {
			idx[k] = i
		}
	}
	slices.SortStableFunc(b.results, func(x, y Result) int {
		return cmp.Or(cmp.Compare(idx[x.Key], idx[y.Key]), cmp.Compare(x.Persona, y.Persona))
	})
	if ctx.Err() != nil {
		return b.results, stopped(ctx, d)
	}
	var limitErr error
	if notRun > 0 {
		limitErr = fmt.Errorf("%w (%s): %d review(s) not run", ErrUsageLimit, strings.Join(slices.Sorted(maps.Keys(b.limited)), ", "), notRun)
	}
	return b.results, errors.Join(limitErr, b.pushAhead(ctx))
}

// allowedEngines maps each persona to the selected engines it may run on,
// most preferred first. A persona that names an engine nobody configured is
// an error.
func allowedEngines(ps []persona.Persona, all, selected []engine.Engine) (map[string][]string, error) {
	out := map[string][]string{}
	for _, p := range ps {
		if len(p.Engines) == 0 {
			for _, e := range selected {
				out[p.Name] = append(out[p.Name], e.Name)
			}
			continue
		}
		for _, n := range p.Engines {
			if !slices.ContainsFunc(all, func(e engine.Engine) bool { return e.Name == n }) {
				return nil, fmt.Errorf("persona %s: unknown engine %q", p.Name, n)
			}
			if slices.ContainsFunc(selected, func(e engine.Engine) bool { return e.Name == n }) {
				out[p.Name] = append(out[p.Name], n)
			}
		}
	}
	return out, nil
}

// queuePR fetches one PR and queues its reviews. Problems with the PR are
// recorded as its result.
func (b *batch) queuePR(ctx context.Context, pw *prWork, ps []persona.Persona, allowed map[string][]string) {
	d, key := b.d, pw.key
	fail := func(err error) {
		b.mu.Lock()
		b.add(Result{Key: key, Status: StatusFailed, Err: err}, "")
		b.mu.Unlock()
	}
	progress(d, "fetching %s", prName(key))
	meta, err := d.FetchPR(ctx, key.Owner, key.Repo, key.Number)
	if err != nil {
		fail(fmt.Errorf("fetch: %w", err))
		return
	}
	if meta.State != "OPEN" {
		fail(fmt.Errorf("PR is %s, not open", meta.State))
		return
	}
	pw.meta = meta
	pw.ref = gitx.PRRef{
		Host: key.Host, Owner: key.Owner, Repo: key.Repo, Number: key.Number,
		BaseRef: meta.BaseRef, HeadSHA: meta.HeadSHA,
		CloneURL: fmt.Sprintf("https://%s/%s/%s.git", key.Host, key.Owner, key.Repo),
	}
	var units []*unit
	var decided []Result
	for _, p := range ps {
		if r := b.existing(key, meta.HeadSHA, p, allowed[p.Name]); r != nil {
			decided = append(decided, *r)
			continue
		}
		engines := slices.Clone(allowed[p.Name])
		if len(p.Engines) == 0 {
			// No preference: a random first choice per review. An idle engine
			// still takes reviews whose first choice is busy.
			rand.Shuffle(len(engines), func(i, j int) { engines[i], engines[j] = engines[j], engines[i] }) //nolint:gosec // spreading load, not security
		}
		units = append(units, &unit{pr: pw, p: p, engines: engines})
	}
	b.mu.Lock()
	for _, r := range decided {
		b.add(r, meta.HeadSHA)
	}
	b.mu.Unlock()
	if len(units) == 0 {
		return
	}
	progress(d, "fetching %s/%s at %s (the first run clones the whole repo)", key.Owner, key.Repo, shortSHA(meta.HeadSHA))
	if pw.diff, err = d.Repos.Prepare(ctx, pw.ref); err != nil {
		fail(fmt.Errorf("prepare repo: %w", err))
		return
	}
	if pw.parent, err = os.MkdirTemp("", "prdash-review-*"); err != nil {
		fail(fmt.Errorf("create temp directory: %w", err))
		return
	}
	b.mu.Lock()
	pw.left = len(units)
	b.pending = append(b.pending, units...)
	b.queued += len(units)
	b.cond.Broadcast()
	b.mu.Unlock()
	progress(d, "%s: queued %d review(s)", prName(key), len(units))
}

// existing returns the pair's result when it needs no run: skipped because
// one of its engines reviewed this head (unless force), or failed because
// that couldn't be checked. It returns nil when the pair should run.
func (b *batch) existing(key reviews.PRKey, head string, p persona.Persona, engines []string) *Result {
	if b.o.Force {
		return nil
	}
	for _, e := range engines {
		rel := reviews.Path(key, e, p.Name, head)
		_, err := os.Stat(filepath.Join(b.d.Store.Root(), filepath.FromSlash(rel)))
		switch {
		case err == nil:
			return &Result{Key: key, Engine: e, Persona: p.Name, Status: StatusSkipped}
		case !errors.Is(err, os.ErrNotExist):
			return &Result{Key: key, Engine: e, Persona: p.Name, Status: StatusFailed, Err: fmt.Errorf("check for existing review: %w", err)}
		}
	}
	return nil
}

// worker runs engine e's reviews until there are none it can take.
func (b *batch) worker(ctx context.Context, e engine.Engine) {
	for {
		u, n, total := b.take(ctx, e.Name)
		if u == nil {
			return
		}
		tag := fmt.Sprintf("[%d/%d] %s %s·%s", n, total, prName(u.pr.key), e.Name, u.p.Name)
		b.finish(ctx, u, e, b.runUnit(ctx, tag, u, e))
	}
}

// take waits for a review engine name can run and claims it. It prefers a
// review whose first choice is this engine. It returns nil when the run is
// stopping, the engine is limited, or no review for it is left or can come.
func (b *batch) take(ctx context.Context, name string) (u *unit, n, total int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		if ctx.Err() != nil || b.limited[name] != nil {
			return nil, 0, 0
		}
		i := slices.IndexFunc(b.pending, func(u *unit) bool { return u.engines[0] == name })
		if i < 0 {
			i = slices.IndexFunc(b.pending, func(u *unit) bool { return slices.Contains(u.engines, name) })
		}
		if i >= 0 {
			u = b.pending[i]
			b.pending = slices.Delete(b.pending, i, i+1)
			b.inflight[u] = true
			b.started++
			return u, b.started, b.queued
		}
		// A running review comes back to the queue if its engine hits a limit.
		canReturn := false
		for r := range b.inflight {
			if slices.Contains(r.engines, name) {
				canReturn = true
				break
			}
		}
		if b.closed && !canReturn {
			return nil, 0, 0
		}
		b.cond.Wait()
	}
}

// finish records a review's result. A usage limit stops the engine and puts
// the review back for another engine. The PR's last review pushes the store.
func (b *batch) finish(ctx context.Context, u *unit, e engine.Engine, res Result) {
	b.mu.Lock()
	delete(b.inflight, u)
	if errors.Is(res.Err, ErrUsageLimit) && ctx.Err() == nil {
		if b.limited[e.Name] == nil {
			b.limited[e.Name] = res.Err
			progress(b.d, "%s: no more %s reviews this run: %s", e.Name, e.Name, reviews.StripControl(res.Err.Error()))
		}
		b.started--
		b.pending = append([]*unit{u}, b.pending...)
		b.cond.Broadcast()
		b.mu.Unlock()
		return
	}
	b.add(res, "")
	u.pr.left--
	done := u.pr.left == 0
	b.cond.Broadcast()
	b.mu.Unlock()
	if !done || ctx.Err() != nil {
		return
	}
	_ = os.RemoveAll(u.pr.parent)
	if err := b.pushAhead(ctx); err != nil {
		progress(b.d, "%s: %v", prName(u.pr.key), err)
	}
}

// allLimited reports whether every selected engine hit a usage limit.
func (b *batch) allLimited() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.engines) > 0 && len(b.limited) == len(b.engines)
}

// add records a result and prints it; head is the PR's head commit, for a
// skipped pair. b.mu must be held.
func (b *batch) add(r Result, head string) {
	b.results = append(b.results, r)
	line(b.d, r, head)
}

// locked runs f holding the store lock.
func (b *batch) locked(ctx context.Context, f func() error) error {
	b.storeMu.Lock()
	defer b.storeMu.Unlock()
	unlock, err := b.d.Store.Lock(ctx, storeLockWait)
	if err != nil {
		return fmt.Errorf("lock review store: %w", err)
	}
	defer unlock()
	return f()
}

// pushAhead pushes when the clone has commits the remote lacks: this run's,
// or ones an earlier run committed but failed to push.
func (b *batch) pushAhead(ctx context.Context) error {
	return b.locked(ctx, func() error {
		n, err := b.d.Store.Ahead(ctx)
		if err != nil {
			return err
		}
		if n == 0 {
			return nil
		}
		progress(b.d, "pushing %d review commit(s)", n)
		if err := b.d.Store.Push(ctx); err != nil {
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

// line prints one result. Engine output (summaries, stderr in errors) is
// untrusted, so control characters are stripped.
func line(d Deps, r Result, head string) {
	if d.Out == nil {
		return
	}
	who := prName(r.Key)
	switch {
	case r.Persona == "":
	case r.Engine == "":
		who += " " + r.Persona
	default:
		who += " " + r.Engine + "·" + r.Persona
	}
	switch r.Status {
	case StatusSkipped:
		_, _ = fmt.Fprintf(d.Out, "%s: skipped (already reviewed at %s)\n", who, shortSHA(head))
	case StatusNotRun:
		_, _ = fmt.Fprintf(d.Out, "%s: not run (its engines hit usage limits)\n", who)
	case StatusFailed:
		_, _ = fmt.Fprintf(d.Out, "%s: failed: %s\n", who, reviews.StripControl(r.Err.Error()))
	default:
		_, _ = fmt.Fprintf(d.Out, "%s: %s — %s\n", who, r.Verdict, reviews.StripControl(r.Summary))
	}
}

// runUnit runs one review and commits it.
func (b *batch) runUnit(ctx context.Context, tag string, u *unit, e engine.Engine) Result {
	d, o, pw, p := b.d, b.o, u.pr, u.p
	key, meta := pw.key, pw.meta
	res := Result{Key: key, Engine: e.Name, Persona: p.Name}
	fail := func(err error) Result {
		res.Status, res.Err = StatusFailed, err
		return res
	}
	rel := reviews.Path(key, e.Name, p.Name, meta.HeadSHA)
	prompt, truncated := BuildPrompt(meta, pw.diff, p)
	req := engine.Request{Prompt: prompt, Context: p.Context, Broker: d.Broker}
	if p.Context == persona.ContextRepo {
		dir, cleanup, err := d.Repos.Throwaway(ctx, pw.ref, pw.parent)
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
		} else if usageLimit(err.Error()) {
			err = fmt.Errorf("%w: %w", ErrUsageLimit, err)
		}
		return fail(err)
	}
	v, summary, details := reviews.ParseOutput(out)
	// An engine may print its limit message and exit 0. Saving that would
	// mark the pair reviewed, so later runs would skip it. Output with a
	// verdict is a review, even if it mentions a rate limit.
	if v == reviews.Unknown && usageLimit(out) {
		return fail(fmt.Errorf("%w: %s", ErrUsageLimit, strings.TrimSpace(out)))
	}
	now := time.Now
	if d.Now != nil {
		now = d.Now
	}
	rev := reviews.Review{
		Engine: e.Name, Persona: p.Name, PersonaRev: p.Rev, Model: e.Model,
		Truncated: truncated, HeadSHA: meta.HeadSHA, Verdict: v, Summary: summary,
		CreatedAt: now().UTC(), Details: details,
	}
	msg := fmt.Sprintf("review: %s %s·%s @%s", prName(key), e.Name, p.Name, shortSHA(meta.HeadSHA))
	if err := b.locked(ctx, func() error { return d.Store.Commit(ctx, rel, rev.Marshal(), msg) }); err != nil {
		return fail(fmt.Errorf("commit review: %w", err))
	}
	res.Status, res.Verdict, res.Summary = StatusDone, v, summary
	return res
}

// syncWriter makes w safe for the workers to share. nil stays nil.
func syncWriter(w io.Writer) io.Writer {
	if w == nil {
		return nil
	}
	if _, ok := w.(*lockedWriter); ok {
		return w
	}
	return &lockedWriter{w: w}
}

type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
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
