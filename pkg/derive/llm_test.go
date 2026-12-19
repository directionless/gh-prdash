package derive

import (
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

func llmRev(engine, persona, sha string, v reviews.Verdict, at int64) reviews.Review {
	return reviews.Review{Engine: engine, Persona: persona, PersonaRev: "rev1", HeadSHA: sha, Verdict: v, CreatedAt: time.Unix(at, 0)}
}

func TestAttachLLM(t *testing.T) {
	rows := []Row{
		{PR: github.PR{Repo: "Osquery/Osquery", Number: 7, HeadSHA: "new"}},
		{PR: github.PR{Repo: "o/r", Number: 8, HeadSHA: "h"}, LLM: []LLMReview{{}}},
	}
	key := reviews.PRKey{Host: "github.com", Owner: "osquery", Repo: "osquery", Number: 7}
	changed := llmRev("claude", "slop", "new", reviews.Green, 30)
	changed.PersonaRev = "old-rev"
	byPR := map[reviews.PRKey][]reviews.Review{
		key: {
			llmRev("ollama", "security", "new", reviews.Yellow, 10),
			llmRev("claude", "security", "new", reviews.Green, 10),
			llmRev("claude", "security", "old", reviews.Red, 20), // newest wins across SHAs
			changed,
			llmRev("claude", "ghost", "new", reviews.Red, 5), // persona no longer on disk
		},
		{Host: "github.com", Owner: "x", Repo: "y", Number: 1}: {llmRev("claude", "security", "z", reviews.Red, 1)},
	}
	revs := map[string]string{"security": "rev1", "slop": "rev2"}
	AttachLLM(rows, "github.com", byPR, revs)

	got := rows[0].LLM
	want := []struct {
		engine, persona string
		v               reviews.Verdict
		stale, changed  bool
	}{
		{"claude", "ghost", reviews.Red, false, false},
		{"claude", "security", reviews.Red, true, false},
		{"claude", "slop", reviews.Green, false, true},
		{"ollama", "security", reviews.Yellow, false, false},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d reviews: %+v", len(got), got)
	}
	for i, w := range want {
		g := got[i]
		if g.Engine != w.engine || g.Persona != w.persona || g.Verdict != w.v || g.Stale != w.stale || g.PersonaChanged != w.changed {
			t.Errorf("[%d] = %s/%s %s stale=%v changed=%v, want %+v", i, g.Engine, g.Persona, g.Verdict, g.Stale, g.PersonaChanged, w)
		}
	}
	if rows[1].LLM != nil {
		t.Errorf("row without reviews kept %+v", rows[1].LLM)
	}
}

func TestLLMSortKey(t *testing.T) {
	cur := func(v reviews.Verdict) LLMReview { return LLMReview{Review: reviews.Review{Verdict: v}} }
	stale := func(v reviews.Verdict) LLMReview { return LLMReview{Review: reviews.Review{Verdict: v}, Stale: true} }
	tests := []struct {
		name string
		llm  []LLMReview
		want int
	}{
		{"red beats green", []LLMReview{cur(reviews.Green), cur(reviews.Red)}, 0},
		{"stale red ignored", []LLMReview{stale(reviews.Red), cur(reviews.Green)}, 3},
		{"unknown before yellow", []LLMReview{cur(reviews.Yellow), cur(reviews.Unknown)}, 1},
		{"only stale", []LLMReview{stale(reviews.Red)}, 4},
		{"none", nil, 4},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LLMSortKey(Row{LLM: tt.llm}); got != tt.want {
				t.Errorf("got %d, want %d", got, tt.want)
			}
		})
	}
}
