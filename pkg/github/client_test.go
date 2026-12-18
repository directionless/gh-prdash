package github

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/directionless/osquery-review-dashboard/pkg/config"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// serve replies to successive requests with the given bodies and records
// request bodies and Authorization headers.
func serve(t *testing.T, bodies ...[]byte) (c *Client, reqs *[]string, auths *[]string) {
	t.Helper()
	var mu sync.Mutex
	reqs, auths = new([]string), new([]string)
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		*reqs = append(*reqs, string(b))
		*auths = append(*auths, r.Header.Get("Authorization"))
		n := min(i, len(bodies)-1)
		i++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(bodies[n])
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, "secret", srv.Client()), reqs, auths
}

var testRepo = config.Repo{Owner: "o", Name: "r"}

func TestFetchPaginates(t *testing.T) {
	c, reqs, auths := serve(t, fixture(t, "page1.json"), fixture(t, "page2.json"))
	prs, err := c.FetchOpenPRs(t.Context(), testRepo)
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 3 {
		t.Fatalf("len = %d, want 3", len(prs))
	}
	if len(*reqs) != 2 {
		t.Fatalf("requests = %d, want 2", len(*reqs))
	}
	if !strings.Contains((*reqs)[1], `"cursor":"c1"`) {
		t.Errorf("second request lacks cursor c1: %s", (*reqs)[1])
	}
	for _, a := range *auths {
		if a != "bearer secret" {
			t.Errorf("Authorization = %q", a)
		}
	}
}

func TestFetchMapsFields(t *testing.T) {
	c, _, _ := serve(t, fixture(t, "page1.json"), fixture(t, "page2.json"))
	prs, err := c.FetchOpenPRs(t.Context(), testRepo)
	if err != nil {
		t.Fatal(err)
	}
	p := prs[0]
	if p.Repo != "o/r" || p.Number != 101 || p.Title != "Fix the thing" || p.URL != "https://github.com/o/r/pull/101" ||
		p.Author != "alice" || p.IsDraft || p.Additions != 12 || p.Deletions != 3 || p.HeadSHA != "sha3" || p.ReviewDecision != "" {
		t.Errorf("scalar fields wrong: %+v", p)
	}
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC); !p.CreatedAt.Equal(want) {
		t.Errorf("CreatedAt = %v", p.CreatedAt)
	}
	if !slices.Equal(p.CommitSHAs, []string{"sha1", "sha2", "sha3"}) {
		t.Errorf("CommitSHAs = %v", p.CommitSHAs)
	}
	if len(p.Reviews) != 2 {
		t.Fatalf("reviews = %d, want 2 (PENDING dropped)", len(p.Reviews))
	}
	r0, r1 := p.Reviews[0], p.Reviews[1]
	if r0.Author != "copilot-pull-request-reviewer" || !r0.IsBot || r0.State != "COMMENTED" || r0.CommitSHA != "sha1" ||
		r0.Body != "Copilot reviewed" || !strings.HasSuffix(r0.URL, "pullrequestreview-1") ||
		!r0.SubmittedAt.Equal(time.Date(2026, 12, 1, 10, 5, 0, 0, time.UTC)) {
		t.Errorf("review 0 wrong: %+v", r0)
	}
	if r1.Author != "bob" || r1.IsBot || r1.State != "CHANGES_REQUESTED" || r1.CommitSHA != "sha2" {
		t.Errorf("review 1 wrong: %+v", r1)
	}
	want := []Check{{"build", CheckPending}, {"lint", CheckPass}, {"EasyCLA", CheckFail}}
	if !slices.Equal(p.Checks, want) {
		t.Errorf("Checks = %v, want %v", p.Checks, want)
	}
	if prs[1].ReviewDecision != "APPROVED" || len(prs[1].Checks) != 0 {
		t.Errorf("PR 102 wrong: %+v", prs[1])
	}
}

func TestFetchGhostAuthor(t *testing.T) {
	c, _, _ := serve(t, fixture(t, "page1.json"), fixture(t, "page2.json"))
	prs, err := c.FetchOpenPRs(t.Context(), testRepo)
	if err != nil {
		t.Fatal(err)
	}
	g := prs[1]
	if g.Author != "ghost" || len(g.Reviews) != 1 || g.Reviews[0].Author != "ghost" || g.Reviews[0].IsBot {
		t.Errorf("ghost mapping wrong: %+v", g)
	}
}

func TestCheckStateMapping(t *testing.T) {
	cases := []struct {
		status, conclusion string
		want               CheckState
	}{
		{"QUEUED", "", CheckPending}, {"COMPLETED", "SUCCESS", CheckPass},
		{"COMPLETED", "NEUTRAL", CheckNeutral}, {"COMPLETED", "SKIPPED", CheckNeutral},
		{"COMPLETED", "FAILURE", CheckFail}, {"COMPLETED", "TIMED_OUT", CheckFail},
	}
	for _, tc := range cases {
		if got := checkRunState(tc.status, tc.conclusion); got != tc.want {
			t.Errorf("checkRunState(%s,%s) = %v, want %v", tc.status, tc.conclusion, got, tc.want)
		}
	}
	for s, want := range map[string]CheckState{"SUCCESS": CheckPass, "PENDING": CheckPending, "EXPECTED": CheckPending, "ERROR": CheckFail, "FAILURE": CheckFail} {
		if got := statusState(s); got != want {
			t.Errorf("statusState(%s) = %v, want %v", s, got, want)
		}
	}
}

func TestFetchGraphQLError(t *testing.T) {
	c, _, _ := serve(t, []byte(`{"errors":[{"message":"Could not resolve to a Repository"}]}`))
	_, err := c.FetchOpenPRs(t.Context(), testRepo)
	if err == nil || !strings.Contains(err.Error(), "Could not resolve to a Repository") || !strings.Contains(err.Error(), "o/r") {
		t.Fatalf("err = %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	_, err = NewClient(srv.URL, "bad", srv.Client()).FetchOpenPRs(t.Context(), testRepo)
	if err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("err = %v; want authentication", err)
	}
}

func TestViewer(t *testing.T) {
	c, _, _ := serve(t, fixture(t, "viewer.json"))
	got, err := c.Viewer(t.Context())
	if err != nil || got != "octocat" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestFetchKeepsNewestCheckRun(t *testing.T) {
	c, _, _ := serve(t, fixture(t, "reruns.json"))
	prs, err := c.FetchOpenPRs(t.Context(), testRepo)
	if err != nil {
		t.Fatal(err)
	}
	// build: FAILURE then re-run SUCCESS in the same workflow -> one pass.
	// test: same name in two workflows -> both kept.
	// lint: null startedAt is oldest -> the dated SUCCESS wins.
	// tie: equal startedAt -> the later one in list order wins.
	want := []Check{
		{"build", CheckPass}, {"test", CheckPass}, {"test", CheckFail},
		{"lint", CheckPass}, {"tie", CheckPass}, {"EasyCLA", CheckPass},
	}
	if got := prs[0].Checks; !slices.Equal(got, want) {
		t.Errorf("Checks = %v, want %v", got, want)
	}
}
