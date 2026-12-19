package main

import (
	"context"
	"log/slog"

	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/persona"
	"github.com/directionless/gh-prdash/pkg/reviews"
	"github.com/directionless/gh-prdash/pkg/web"
)

// storeSource feeds the dashboard from the review store clone.
type storeSource struct {
	store       gitx.Store
	personasDir string
}

var _ web.ReviewSource = storeSource{}

// Load pulls the store, then reads every review in it, holding the store
// lock. Only a failed pull, or a lock held by a running review (gitx.ErrBusy,
// so this refresh keeps the last reviews), is an error: a review file that
// won't parse is logged and skipped, and a persona directory that won't load
// is logged and leaves no revisions, so neither hides the reviews that did
// load.
func (s storeSource) Load(ctx context.Context) (map[reviews.PRKey][]reviews.Review, map[string]string, error) {
	unlock, err := s.store.Lock(ctx, 0)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	if err := s.store.Sync(ctx); err != nil {
		return nil, nil, err
	}
	byPR, errs := reviews.ReadTree(s.store.Dir)
	for _, err := range errs {
		slog.Warn("skipping review file", "err", err)
	}
	revs := map[string]string{}
	ps, err := persona.LoadDir(s.personasDir)
	if err != nil {
		slog.Warn("loading personas; reviews won't be marked persona changed", "err", err)
	} else {
		revs = persona.Revs(ps)
	}
	return byPR, revs, nil
}
