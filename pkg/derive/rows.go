package derive

import (
	"slices"
	"strings"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/github"
)

// Lane is a swimlane on the page.
type Lane string

// The lanes.
const (
	LaneReady    Lane = "ready"
	LanePushed   Lane = "pushed"
	LaneWaiting  Lane = "waiting"
	LaneApproved Lane = "approved"
	LaneNew      Lane = "new"
	LaneMine     Lane = "mine"
)

// LaneOrder is the top-to-bottom order of lanes.
var LaneOrder = []Lane{LaneReady, LanePushed, LaneWaiting, LaneApproved, LaneNew, LaneMine}

// Title is the lane heading.
func (l Lane) Title() string {
	switch l {
	case LaneReady:
		return "Ready to merge"
	case LanePushed:
		return "Author pushed since your review"
	case LaneWaiting:
		return "Waiting on author"
	case LaneApproved:
		return "You approved · waiting on others"
	case LaneNew:
		return "Not yet looked at"
	case LaneMine:
		return "Your PRs"
	default:
		return string(l)
	}
}

// Label is the lane's name in a table cell, short enough for a pill.
func (l Lane) Label() string {
	switch l {
	case LaneReady:
		return "ready"
	case LanePushed:
		return "re-review"
	case LaneWaiting:
		return "waiting"
	case LaneApproved:
		return "approved"
	case LaneNew:
		return "new"
	case LaneMine:
		return "mine"
	default:
		return string(l)
	}
}

// SortKey is the lane's place in LaneOrder.
func (l Lane) SortKey() int { return slices.Index(LaneOrder, l) }

// Hint is the short explanation shown beside the heading.
func (l Lane) Hint() string {
	switch l {
	case LaneReady:
		return "approved per repo rules, CI green"
	case LanePushed:
		return "your review is on an older commit"
	case LaneWaiting:
		return "you commented or requested changes"
	case LaneApproved:
		return "needs another approval or green CI"
	case LaneNew:
		return "you haven't reviewed"
	case LaneMine:
		return ""
	default:
		return ""
	}
}

// Row is one PR ready to display.
type Row struct {
	PR      github.PR
	AgeDays int
	CLA, CI Status
	Reviews Reviews
	Lane    Lane
	DiffURL string      // PR.URL + "/files"
	LLM     []LLMReview // newest per (engine, persona), sorted by engine then persona; set by AttachLLM
}

func chooseLane(pr github.PR, viewer string, rv Reviews, cla, ci Status) Lane {
	if viewer != "" && sameLogin(pr.Author, viewer) {
		return LaneMine
	}
	v := rv.Viewer
	if v.State == StateApproved && !v.StateStale && ci == StatusPass && cla != StatusFail {
		switch pr.ReviewDecision {
		case "APPROVED":
			return LaneReady
		case "":
			if slices.ContainsFunc(rv.Others, func(p PersonReview) bool { return p.State == StateApproved }) {
				return LaneReady
			}
		}
	}
	if v.State != StateNone && v.Outdated() {
		return LanePushed
	}
	switch v.State {
	case StateChanges, StateCommented, StateDismissed:
		return LaneWaiting
	case StateApproved:
		return LaneApproved
	case StateNone:
	}
	return LaneNew
}

// BuildRows turns PRs into display rows, grouped in LaneOrder. Within a lane
// the oldest PR comes first; in the new lane, PRs with failing CLA or CI go last.
func BuildRows(prs []github.PR, viewer string, cfgRepos map[string]config.Repo, copilotLogin string, ignore []string, now time.Time) []Row {
	byLane := map[Lane][]Row{}
	for _, pr := range prs {
		repo := cfgRepos[pr.Repo]
		cla := CLAStatus(pr.Checks, repo.CLACheck)
		ci := CIStatus(pr.Checks, repo.CLACheck)
		rv := SummarizeReviews(pr, viewer, copilotLogin, ignore)
		lane := chooseLane(pr, viewer, rv, cla, ci)
		byLane[lane] = append(byLane[lane], Row{
			PR:      pr,
			AgeDays: int(now.Sub(pr.CreatedAt).Hours() / 24),
			CLA:     cla,
			CI:      ci,
			Reviews: rv,
			Lane:    lane,
			DiffURL: strings.TrimSuffix(pr.URL, "/") + "/files",
		})
	}
	var out []Row
	for _, l := range LaneOrder {
		rows := byLane[l]
		slices.SortStableFunc(rows, func(a, b Row) int { return a.PR.CreatedAt.Compare(b.PR.CreatedAt) })
		if l == LaneNew {
			broken := func(r Row) bool { return r.CLA == StatusFail || r.CI == StatusFail }
			slices.SortStableFunc(rows, func(a, b Row) int {
				switch {
				case broken(a) == broken(b):
					return 0
				case broken(a):
					return 1
				default:
					return -1
				}
			})
		}
		out = append(out, rows...)
	}
	return out
}
