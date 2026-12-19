package derive

import (
	"slices"
	"strings"

	"github.com/directionless/gh-prdash/pkg/github"
)

// ReviewState is one person's standing on a PR.
type ReviewState string

// The review states. The empty state means the person never reviewed.
const (
	StateNone      ReviewState = ""
	StateApproved  ReviewState = "approved"
	StateChanges   ReviewState = "changes"
	StateCommented ReviewState = "commented"
	StateDismissed ReviewState = "dismissed"
)

// PersonReview is one person's review state and how out of date it is.
type PersonReview struct {
	Login       string
	State       ReviewState
	Stale       bool // latest review of any kind is not on HeadSHA
	PushesSince int  // commits after the reviewed SHA; -1 = unknown (SHA not in CommitSHAs, e.g. force-push)
	URL         string
	StateSHA    string // commit SHA of the review that set State
	StateStale  bool   // StateSHA is not HeadSHA
}

// Outdated reports whether the pill should show as out of date: the person's
// latest review is on an older commit, or their approval is.
func (p PersonReview) Outdated() bool {
	return p.Stale || (p.State == StateApproved && p.StateStale)
}

// CopilotReview is Copilot's standing on a PR.
type CopilotReview struct {
	Verdict     Verdict // latest non-failed verdict; VerdictNone when Copilot never produced one
	Stale       bool    // that verdict's review is not on HeadSHA
	PushesSince int     // commits after that verdict's review; -1 = unknown (force-push)
	URL         string  // that verdict's review
	LastFailed  bool    // Copilot's most recent attempt (any SHA) was VerdictFailed: worth re-requesting
}

// Reviews is the review picture of one PR relative to the viewer.
type Reviews struct {
	Viewer  PersonReview   // State "" when the viewer never reviewed
	Others  []PersonReview // humans except viewer, PR author, bots, ignored logins; sorted by Login
	Copilot CopilotReview  // Verdict VerdictNone when absent
}

func sameLogin(a, b string) bool { return strings.EqualFold(a, b) }

func botless(s string) string { return strings.TrimSuffix(strings.ToLower(s), "[bot]") }

// SummarizeReviews works out each person's review state on pr. Reviews are
// taken as oldest first. An empty viewer matches nobody.
func SummarizeReviews(pr github.PR, viewer, copilotLogin string, ignore []string) Reviews {
	var out Reviews
	byPerson := map[string][]github.Review{}
	var order []string // lowercase keys, first-seen
	var copilot []github.Review

	for _, r := range pr.Reviews {
		if copilotLogin != "" && botless(r.Author) == botless(copilotLogin) {
			copilot = append(copilot, r)
			continue
		}
		k := strings.ToLower(r.Author)
		if _, ok := byPerson[k]; !ok {
			order = append(order, k)
		}
		byPerson[k] = append(byPerson[k], r)
	}

	out.Viewer = PersonReview{State: StateNone}
	if viewer != "" {
		if rs := byPerson[strings.ToLower(viewer)]; len(rs) > 0 {
			out.Viewer = personReview(pr, rs)
		}
	}

	for _, k := range order {
		rs := byPerson[k]
		author := rs[0].Author
		if viewer != "" && sameLogin(author, viewer) {
			continue
		}
		if sameLogin(author, pr.Author) {
			continue
		}
		if slices.ContainsFunc(rs, func(r github.Review) bool { return r.IsBot }) {
			continue
		}
		if slices.ContainsFunc(ignore, func(i string) bool { return sameLogin(i, author) }) {
			continue
		}
		out.Others = append(out.Others, personReview(pr, rs))
	}
	slices.SortFunc(out.Others, func(a, b PersonReview) int {
		if c := strings.Compare(strings.ToLower(a.Login), strings.ToLower(b.Login)); c != 0 {
			return c
		}
		return strings.Compare(a.Login, b.Login)
	})

	out.Copilot = copilotReview(pr, copilot)
	return out
}

// personReview summarises one person's reviews, oldest first and non-empty.
func personReview(pr github.PR, rs []github.Review) PersonReview {
	last := rs[len(rs)-1]
	p := PersonReview{Login: last.Author, URL: last.URL}
	for i := len(rs) - 1; i >= 0; i-- {
		if s := stateOf(rs[i].State); s != StateNone && s != StateCommented {
			p.State, p.URL, p.StateSHA = s, rs[i].URL, rs[i].CommitSHA
			break
		}
	}
	if p.State == StateNone {
		for _, r := range rs {
			if stateOf(r.State) == StateCommented {
				p.State = StateCommented
				p.URL, p.StateSHA = last.URL, last.CommitSHA
				break
			}
		}
	}
	p.PushesSince = pushesSince(pr, last.CommitSHA)
	p.Stale = last.CommitSHA != pr.HeadSHA
	p.StateStale = p.State != StateNone && p.StateSHA != pr.HeadSHA
	return p
}

// pushesSince counts the commits after sha on pr, or -1 when sha is not
// among them (a force-push replaced it).
func pushesSince(pr github.PR, sha string) int {
	if i := slices.Index(pr.CommitSHAs, sha); i >= 0 {
		return len(pr.CommitSHAs) - 1 - i
	}
	return -1
}

func stateOf(s string) ReviewState {
	switch s {
	case "APPROVED":
		return StateApproved
	case "CHANGES_REQUESTED":
		return StateChanges
	case "COMMENTED":
		return StateCommented
	case "DISMISSED":
		return StateDismissed
	}
	return StateNone
}

func copilotReview(pr github.PR, rs []github.Review) CopilotReview {
	var c CopilotReview
	for i := len(rs) - 1; i >= 0; i-- {
		v := ParseCopilotVerdict(rs[i].Body)
		if i == len(rs)-1 && v == VerdictFailed {
			c.LastFailed = true
		}
		if v == VerdictFailed {
			continue
		}
		c.Verdict, c.URL, c.Stale = v, rs[i].URL, rs[i].CommitSHA != pr.HeadSHA
		c.PushesSince = pushesSince(pr, rs[i].CommitSHA)
		break
	}
	return c
}
