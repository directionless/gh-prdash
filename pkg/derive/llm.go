package derive

import (
	"cmp"
	"slices"
	"strings"

	"github.com/directionless/gh-prdash/pkg/reviews"
)

// LLMReview is the newest stored review by one engine and persona, as it
// relates to the PR now.
type LLMReview struct {
	reviews.Review
	Stale          bool // reviewed a head other than the PR's current one
	PersonaChanged bool // the persona file changed since the review ran
}

// noLLMKey sorts PRs without a current-head review after every verdict.
const noLLMKey = 4

// prKey folds owner and repo to lower case: GitHub names are
// case-insensitive, and the store keeps whatever case the review was run with.
func prKey(host, owner, repo string, number int) reviews.PRKey {
	return reviews.PRKey{Host: strings.ToLower(host), Owner: strings.ToLower(owner), Repo: strings.ToLower(repo), Number: number}
}

// AttachLLM sets each row's LLM to the newest review per (engine, persona)
// for that PR on host, sorted by engine then persona. Reviews for PRs not in
// rows are ignored. A persona missing from personaRevs is never marked
// changed: there is nothing to compare against.
func AttachLLM(rows []Row, host string, byPR map[reviews.PRKey][]reviews.Review, personaRevs map[string]string) {
	lookup := make(map[reviews.PRKey][]reviews.Review, len(byPR))
	for k, rs := range byPR {
		lk := prKey(k.Host, k.Owner, k.Repo, k.Number)
		lookup[lk] = append(lookup[lk], rs...)
	}
	for i := range rows {
		pr := rows[i].PR
		owner, repo, _ := strings.Cut(pr.Repo, "/")
		rows[i].LLM = newestLLM(lookup[prKey(host, owner, repo, pr.Number)], pr.HeadSHA, personaRevs)
	}
}

func newestLLM(rs []reviews.Review, head string, personaRevs map[string]string) []LLMReview {
	type pair struct{ engine, persona string }
	newest := map[pair]reviews.Review{}
	for _, r := range rs {
		p := pair{r.Engine, r.Persona}
		if cur, ok := newest[p]; !ok || r.CreatedAt.After(cur.CreatedAt) {
			newest[p] = r
		}
	}
	if len(newest) == 0 {
		return nil
	}
	out := make([]LLMReview, 0, len(newest))
	for _, r := range newest {
		rev, known := personaRevs[r.Persona]
		out = append(out, LLMReview{
			Review:         r,
			Stale:          r.HeadSHA != head,
			PersonaChanged: known && r.PersonaRev != rev,
		})
	}
	slices.SortFunc(out, func(a, b LLMReview) int {
		return cmp.Or(cmp.Compare(a.Engine, b.Engine), cmp.Compare(a.Persona, b.Persona))
	})
	return out
}

// LLMSortKey is reviews.WorseFirst of the worst current-head review, or 4
// when the PR has none.
func LLMSortKey(r Row) int {
	key := noLLMKey
	for _, l := range r.LLM {
		if !l.Stale {
			key = min(key, reviews.WorseFirst(l.Verdict))
		}
	}
	return key
}
