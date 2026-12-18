package derive

import (
	"strings"
	"testing"
	"time"

	"github.com/directionless/osquery-review-dashboard/pkg/config"
	"github.com/directionless/osquery-review-dashboard/pkg/github"
)

func TestChooseLane(t *testing.T) {
	approved := PersonReview{State: StateApproved}
	other := []PersonReview{{Login: "bob", State: StateApproved}}
	tests := []struct {
		name     string
		author   string
		viewer   string
		decision string
		rv       Reviews
		cla, ci  Status
		want     Lane
	}{
		{"mine", "Me", "me", "", Reviews{Viewer: approved}, StatusPass, StatusPass, LaneMine},
		{"empty viewer and author not mine", "", "", "", Reviews{}, StatusNone, StatusNone, LaneNew},
		{"ready via decision", "a", "me", "APPROVED", Reviews{Viewer: approved}, StatusPass, StatusPass, LaneReady},
		{"ready via other approval", "a", "me", "", Reviews{Viewer: approved, Others: other}, StatusNone, StatusPass, LaneReady},
		{"approved no decision no other", "a", "me", "", Reviews{Viewer: approved}, StatusPass, StatusPass, LaneApproved},
		{"approved ci pending", "a", "me", "APPROVED", Reviews{Viewer: approved}, StatusPass, StatusPending, LaneApproved},
		{"approved cla fail", "a", "me", "APPROVED", Reviews{Viewer: approved}, StatusFail, StatusPass, LaneApproved},
		{"approved stale", "a", "me", "APPROVED", Reviews{Viewer: PersonReview{State: StateApproved, Stale: true}}, StatusPass, StatusPass, LanePushed},
		{"changes", "a", "me", "", Reviews{Viewer: PersonReview{State: StateChanges}}, StatusPass, StatusPass, LaneWaiting},
		{"commented stale", "a", "me", "", Reviews{Viewer: PersonReview{State: StateCommented, Stale: true}}, StatusPass, StatusPass, LanePushed},
		{"dismissed", "a", "me", "", Reviews{Viewer: PersonReview{State: StateDismissed}}, StatusPass, StatusPass, LaneWaiting},
		{"new", "a", "me", "", Reviews{}, StatusPass, StatusPass, LaneNew},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pr := github.PR{Author: tt.author, ReviewDecision: tt.decision}
			if got := chooseLane(pr, tt.viewer, tt.rv, tt.cla, tt.ci); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLaneText(t *testing.T) {
	for _, l := range LaneOrder {
		if l.Title() == "" {
			t.Errorf("lane %q has no title", l)
		}
	}
	if LaneMine.Hint() != "" || LaneReady.Hint() != "you + someone else approved, CI green" {
		t.Error("unexpected hints")
	}
}

func TestBuildRowsOrder(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	mk := func(n int, age int, ci github.CheckState) github.PR {
		return github.PR{
			Repo: "o/r", Number: n, URL: "https://github.com/o/r/pull/" + string(rune('0'+n)), Author: "a",
			CreatedAt: now.Add(-time.Duration(age) * day),
			Checks:    []github.Check{{Name: "build", State: ci}},
		}
	}
	prs := []github.PR{
		mk(1, 10, github.CheckFail), // oldest, CI fail
		mk(2, 5, github.CheckPass),
		mk(3, 1, github.CheckPass),
	}
	rows := BuildRows(prs, "me", map[string]config.Repo{}, "", nil, now)
	var got []int
	for _, r := range rows {
		got = append(got, r.PR.Number)
	}
	if want := []int{2, 3, 1}; len(got) != 3 || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("order %v, want %v", got, want)
	}
	if rows[2].AgeDays != 10 {
		t.Errorf("AgeDays = %d, want 10", rows[2].AgeDays)
	}
	if !strings.HasSuffix(rows[0].DiffURL, "/files") {
		t.Errorf("DiffURL = %q", rows[0].DiffURL)
	}
	if rows[0].CLA != StatusNone || rows[0].Lane != LaneNew {
		t.Errorf("CLA %q lane %q", rows[0].CLA, rows[0].Lane)
	}
}

func TestBuildRowsLaneGrouping(t *testing.T) {
	now := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	prs := []github.PR{
		{Repo: "o/r", Number: 1, Author: "me", CreatedAt: now},
		{Repo: "o/r", Number: 2, Author: "a", CreatedAt: now},
	}
	rows := BuildRows(prs, "me", nil, "", nil, now)
	if rows[0].Lane != LaneNew || rows[1].Lane != LaneMine {
		t.Errorf("lanes %q %q", rows[0].Lane, rows[1].Lane)
	}
}
