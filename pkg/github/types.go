// Package github fetches open pull requests and their review state from the
// GitHub GraphQL API. It only reads; it never sends mutations.
package github

import "time"

// CheckState is the normalised state of one check or status.
type CheckState int

// The check states.
const (
	CheckPass CheckState = iota
	CheckFail
	CheckPending
	CheckNeutral
)

// Check is one CheckRun or commit StatusContext on a PR's head commit.
type Check struct {
	Name  string
	State CheckState
}

// Review is one submitted review.
type Review struct {
	Author      string // "ghost" when null
	IsBot       bool   // author __typename == "Bot"
	State       string // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED
	CommitSHA   string
	Body        string
	URL         string
	SubmittedAt time.Time
}

// PR is one open pull request.
type PR struct {
	Repo                 string // "owner/name"
	Number               int
	Title, URL           string
	Author               string // "ghost" when null
	CreatedAt            time.Time
	IsDraft              bool
	Additions, Deletions int
	HeadSHA              string
	ReviewDecision       string   // "" when null
	CommitSHAs           []string // last 100 commit oids, oldest first
	Reviews              []Review // oldest first
	Checks               []Check
	Milestone            Milestone // zero when the PR has none
}

// Milestone is the milestone a PR is filed under.
type Milestone struct {
	Title, URL string
	DueOn      time.Time // zero when it has no due date
}

// PRMeta is the metadata of one pull request, open or not.
type PRMeta struct {
	Repo        string // "owner/name"
	Number      int
	Title, Body string
	Author      string // "ghost" when null
	URL         string
	HeadSHA     string
	BaseRef     string
	State       string // OPEN | CLOSED | MERGED
}
