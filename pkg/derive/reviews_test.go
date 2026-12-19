package derive

import (
	"reflect"
	"testing"

	"github.com/directionless/gh-prdash/pkg/github"
)

const (
	bodyGreen  = "### 🟢 Looks good"
	bodyYellow = "### 🟡 Some comments"
	bodyFailed = "Copilot was unable to review this pull request because of quota"
)

func rev(author, state, sha string) github.Review {
	return github.Review{Author: author, State: state, CommitSHA: sha, URL: "u/" + author + "/" + state + "/" + sha}
}

func prWith(head string, commits []string, reviews ...github.Review) github.PR {
	return github.PR{Author: "pat", HeadSHA: head, CommitSHAs: commits, Reviews: reviews}
}

func TestViewerApprovedThenReplied(t *testing.T) {
	pr := prWith("h", []string{"h"}, rev("me", "APPROVED", "h"), rev("me", "COMMENTED", "h"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if got.State != "approved" || got.Stale || got.PushesSince != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestViewerStaleCount(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"}, rev("me", "APPROVED", "a"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if !got.Stale || got.PushesSince != 2 {
		t.Fatalf("got %+v", got)
	}
}

func TestViewerForcePushed(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"}, rev("me", "APPROVED", "zzz"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if !got.Stale || got.PushesSince != -1 {
		t.Fatalf("got %+v", got)
	}
}

func TestViewerNeverReviewed(t *testing.T) {
	pr := prWith("c", []string{"c"}, rev("bob", "APPROVED", "c"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if got.State != "" {
		t.Fatalf("got %+v", got)
	}
	if SummarizeReviews(pr, "", "copilot", nil).Viewer.State != "" {
		t.Fatal("empty viewer must match nobody")
	}
}

func TestDismissedKeepsHistory(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"}, rev("me", "APPROVED", "a"), rev("me", "DISMISSED", "a"))
	got := SummarizeReviews(pr, "ME", "copilot", nil).Viewer
	if got.State != "dismissed" || !got.Stale {
		t.Fatalf("got %+v", got)
	}
}

func TestOthersFiltering(t *testing.T) {
	bot := rev("dependabot", "COMMENTED", "c")
	bot.IsBot = true
	pr := prWith("c", []string{"c"},
		rev("me", "APPROVED", "c"),
		rev("pat", "COMMENTED", "c"),
		bot,
		rev("noisy", "APPROVED", "c"),
		rev("copilot-pull-request-reviewer", "COMMENTED", "c"),
		rev("bob", "APPROVED", "c"),
		rev("Alice", "COMMENTED", "c"),
	)
	got := SummarizeReviews(pr, "me", "copilot-pull-request-reviewer", []string{"Noisy"}).Others
	if len(got) != 2 || got[0].Login != "Alice" || got[0].State != "commented" || got[1].Login != "bob" || got[1].State != "approved" {
		t.Fatalf("got %+v", got)
	}
}

func TestViewerNotInOthersEvenIfAuthor(t *testing.T) {
	pr := prWith("c", []string{"c"}, rev("pat", "COMMENTED", "c"))
	got := SummarizeReviews(pr, "pat", "copilot", nil)
	if len(got.Others) != 0 || got.Viewer.State != "commented" {
		t.Fatalf("got %+v", got)
	}
}

func TestCopilotLatest(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"},
		withBody(rev("copilot", "COMMENTED", "a"), bodyGreen),
		withBody(rev("copilot", "COMMENTED", "c"), bodyYellow),
	)
	got := SummarizeReviews(pr, "me", "copilot", nil).Copilot
	if got.Verdict != VerdictYellow || got.Stale || got.LastFailed || got.URL == "" {
		t.Fatalf("got %+v", got)
	}
	none := SummarizeReviews(prWith("c", []string{"c"}), "me", "copilot", nil).Copilot
	if !reflect.DeepEqual(none, CopilotReview{}) {
		t.Fatalf("got %+v", none)
	}
}

func TestCopilotFailedAfterVerdict(t *testing.T) {
	pr := prWith("d", []string{"c", "d"},
		withBody(rev("copilot", "COMMENTED", "c"), bodyYellow),
		withBody(rev("copilot", "COMMENTED", "d"), bodyFailed),
		withBody(rev("copilot", "COMMENTED", "d"), bodyFailed),
	)
	got := SummarizeReviews(pr, "me", "copilot", nil).Copilot
	if got.Verdict != VerdictYellow || !got.LastFailed || !got.Stale {
		t.Fatalf("got %+v", got)
	}
	only := prWith("d", []string{"d"}, withBody(rev("copilot", "COMMENTED", "d"), bodyFailed))
	got = SummarizeReviews(only, "me", "copilot", nil).Copilot
	if got.Verdict != VerdictNone || !got.LastFailed {
		t.Fatalf("got %+v", got)
	}
}

func TestCopilotBotSuffix(t *testing.T) {
	for _, c := range []struct{ author, login string }{
		{"copilot-pull-request-reviewer[bot]", "copilot-pull-request-reviewer"},
		{"copilot-pull-request-reviewer", "copilot-pull-request-reviewer[bot]"},
	} {
		r := withBody(rev(c.author, "COMMENTED", "c"), bodyGreen)
		r.IsBot = true
		s := SummarizeReviews(prWith("c", []string{"c"}, r), "me", c.login, nil)
		if s.Copilot.Verdict != VerdictGreen || len(s.Others) != 0 {
			t.Fatalf("%+v: got %+v", c, s)
		}
	}
}

func withBody(r github.Review, body string) github.Review {
	r.Body = body
	return r
}

func TestViewerStateSHA(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"}, rev("me", "APPROVED", "a"), rev("me", "COMMENTED", "c"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if got.State != StateApproved || got.Stale || got.StateSHA != "a" || !got.StateStale {
		t.Fatalf("got %+v", got)
	}
	pr = prWith("c", []string{"a", "b", "c"}, rev("me", "APPROVED", "a"), rev("me", "APPROVED", "c"))
	got = SummarizeReviews(pr, "me", "copilot", nil).Viewer
	if got.StateSHA != "c" || got.StateStale {
		t.Fatalf("got %+v", got)
	}
}

func TestOthersSortedCaseInsensitively(t *testing.T) {
	pr := prWith("h", []string{"h"}, rev("Bob", "APPROVED", "h"), rev("alice", "APPROVED", "h"))
	got := SummarizeReviews(pr, "me", "copilot", nil).Others
	if len(got) != 2 || got[0].Login != "alice" || got[1].Login != "Bob" {
		t.Fatalf("got %+v", got)
	}
}

func TestCopilotPushesSince(t *testing.T) {
	pr := prWith("c", []string{"a", "b", "c"}, withBody(rev("copilot", "COMMENTED", "a"), bodyYellow))
	if got := SummarizeReviews(pr, "me", "copilot", nil).Copilot; !got.Stale || got.PushesSince != 2 {
		t.Fatalf("got %+v", got)
	}
	gone := prWith("c", []string{"b", "c"}, withBody(rev("copilot", "COMMENTED", "a"), bodyYellow))
	if got := SummarizeReviews(gone, "me", "copilot", nil).Copilot; got.PushesSince != -1 {
		t.Fatalf("force-pushed: got %+v", got)
	}
}
