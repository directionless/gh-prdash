package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/derive"
	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// fetch drives h and returns the status, headers and body.
func fetch(t *testing.T, h http.Handler, method, path string) (int, http.Header, string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	res := rec.Result()
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, res.Header, string(b)
}

// pageFor serves a store seeded with prs from one repo o/r, viewer "me".
func pageFor(t *testing.T, cfg *config.Config, errs map[string]error, prs ...github.PR) (http.Handler, *fakeFetcher) {
	t.Helper()
	f := &fakeFetcher{viewer: "me"}
	f.set(errs, map[string][]github.PR{"o/r": prs})
	s := NewStore(cfg, f, nil, fixedNow)
	s.Refresh(context.Background())
	return Handler(s, slog.New(slog.DiscardHandler)), f
}

func oneRepoCfg() *config.Config {
	return &config.Config{Repos: []config.Repo{{Owner: "o", Name: "r"}}, CopilotLogin: "copilot", RefreshEvery: 3600e9}
}

func wpr(n int, author string) github.PR {
	p := pr("o/r", n, author)
	p.URL = "https://github.com/o/r/pull/" + itoa(n)
	p.HeadSHA = "c3"
	p.CommitSHAs = []string{"c1", "c2", "c3"}
	return p
}

func itoa(n int) string { return strconv.Itoa(n) }

func getPage(t *testing.T, h http.Handler) string {
	t.Helper()
	code, _, body := fetch(t, h, http.MethodGet, "/")
	if code != http.StatusOK {
		t.Fatalf("GET / = %d", code)
	}
	return body
}

func TestPageEscapesHostileTitle(t *testing.T) {
	p := wpr(1, "<b>x</b>")
	p.Title = `<script>alert(1)</script>"><img src=x onerror=y>`
	h, _ := pageFor(t, oneRepoCfg(), nil, p)
	body := getPage(t, h)
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Error("escaped title missing")
	}
	for _, bad := range []string{"<script>alert", "<img src=x", "<b>x</b>"} {
		if strings.Contains(body, bad) {
			t.Errorf("body contains raw %q", bad)
		}
	}
}

func TestPageLanesAndFlat(t *testing.T) {
	newPR := wpr(1, "x")
	pushed := wpr(2, "y")
	pushed.Reviews = []github.Review{{Author: "me", State: "COMMENTED", CommitSHA: "c1"}}
	mine := wpr(3, "me")
	h, _ := pageFor(t, oneRepoCfg(), nil, newPR, pushed, mine)
	body := getPage(t, h)

	secs := regexp.MustCompile(`<section class="l-(\w+)`).FindAllStringSubmatch(body, -1)
	var got []string
	for _, m := range secs {
		got = append(got, m[1])
	}
	if strings.Join(got, ",") != "pushed,new,mine" {
		t.Fatalf("sections = %v", got)
	}
	if !strings.Contains(body, `class="l-mine collapsed"`) {
		t.Error("mine lane not collapsed by default")
	}
	_, flat, ok := strings.Cut(body, `id="flat-view"`)
	if !ok {
		t.Fatal("no flat-view")
	}
	for n, want := range map[int]int{1: 1, 2: 1, 3: 0} {
		link := `href="https://github.com/o/r/pull/` + itoa(n) + `"`
		if c := strings.Count(flat, link); c != want {
			t.Errorf("flat has PR %d %d times, want %d", n, c, want)
		}
	}
}

func TestPageLinks(t *testing.T) {
	p := wpr(7, "x")
	p.Additions, p.Deletions = 12, 3
	h, _ := pageFor(t, oneRepoCfg(), nil, p)
	body := getPage(t, h)
	for _, want := range []string{
		`href="https://github.com/o/r/pull/7"`,
		`href="https://github.com/o/r/pull/7/files"`,
		"+12", "−3",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestPageStaleAndErrors(t *testing.T) {
	a := wpr(1, "x")
	a.Reviews = []github.Review{{Author: "me", State: "APPROVED", CommitSHA: "c1"}}
	b := wpr(2, "y")
	b.Reviews = []github.Review{{Author: "me", State: "APPROVED", CommitSHA: "gone"}}
	h, _ := pageFor(t, oneRepoCfg(), map[string]error{"o/other": io.ErrUnexpectedEOF}, a, b)
	body := getPage(t, h)
	if !strings.Contains(body, "2 commits since") {
		t.Error("missing 2 commits since")
	}
	if !strings.Contains(body, "updated since") {
		t.Error("missing updated since")
	}

	f := &fakeFetcher{viewer: "me"}
	f.set(map[string]error{"o/r": io.ErrUnexpectedEOF}, nil)
	s := NewStore(oneRepoCfg(), f, nil, fixedNow)
	s.Refresh(context.Background())
	body = getPage(t, Handler(s, slog.New(slog.DiscardHandler)))
	if !strings.Contains(body, "o/r: unexpected EOF") {
		t.Error("error banner missing")
	}
}

func TestPageLoading(t *testing.T) {
	s := NewStore(oneRepoCfg(), &fakeFetcher{}, nil, fixedNow)
	body := getPage(t, Handler(s, slog.New(slog.DiscardHandler)))
	if !strings.Contains(body, "loading") {
		t.Error("no loading state")
	}
}

func TestPageNoCLAColumn(t *testing.T) {
	h, _ := pageFor(t, oneRepoCfg(), nil, wpr(1, "x"))
	if strings.Contains(getPage(t, h), ">CLA<") {
		t.Error("CLA header present without cla_check")
	}
	cfg := oneRepoCfg()
	cfg.Repos[0].CLACheck = regexp.MustCompile("cla")
	h, _ = pageFor(t, cfg, nil, wpr(1, "x"))
	if !strings.Contains(getPage(t, h), ">CLA<") {
		t.Error("CLA header missing with cla_check")
	}
}

func TestPageCSP(t *testing.T) {
	h, _ := pageFor(t, oneRepoCfg(), nil, wpr(1, "x"))
	_, hdr, _ := fetch(t, h, http.MethodGet, "/")
	want := "default-src 'self'; style-src 'self'; script-src 'self'"
	if got := hdr.Get("Content-Security-Policy"); got != want {
		t.Errorf("CSP = %q", got)
	}
}

func TestRefreshRedirects(t *testing.T) {
	h, f := pageFor(t, oneRepoCfg(), nil, wpr(1, "x"))
	f.set(nil, map[string][]github.PR{"o/r": {wpr(1, "x"), wpr(2, "y")}})
	code, hdr, _ := fetch(t, h, http.MethodPost, "/refresh")
	if code != http.StatusSeeOther || hdr.Get("Location") != "/" {
		t.Fatalf("POST /refresh = %d %q", code, hdr.Get("Location"))
	}
	if !strings.Contains(getPage(t, h), "pull/2") {
		t.Error("refresh did not refetch")
	}
	if code, _, _ := fetch(t, h, http.MethodGet, "/refresh"); code != http.StatusMethodNotAllowed {
		t.Errorf("GET /refresh = %d", code)
	}
}

func TestStaticAndHealth(t *testing.T) {
	h, _ := pageFor(t, oneRepoCfg(), nil)
	for _, p := range []string{"/healthz", "/static/app.js", "/static/app.css"} {
		if code, _, _ := fetch(t, h, http.MethodGet, p); code != http.StatusOK {
			t.Errorf("GET %s = %d", p, code)
		}
	}
	if code, _, _ := fetch(t, h, http.MethodGet, "/nope"); code != http.StatusNotFound {
		t.Errorf("GET /nope = %d", code)
	}
}

func TestPageOutdatedApproval(t *testing.T) {
	a := wpr(1, "x")
	a.Reviews = []github.Review{
		{Author: "me", State: "APPROVED", CommitSHA: "c1"},
		{Author: "me", State: "COMMENTED", CommitSHA: "c3"},
	}
	h, _ := pageFor(t, oneRepoCfg(), nil, a)
	if body := getPage(t, h); !strings.Contains(body, "approval on an older commit") {
		t.Error("missing outdated approval note")
	}
}

// ctxFetcher fails a fetch whose context is already cancelled.
type ctxFetcher struct{ fakeFetcher }

func (f *ctxFetcher) FetchOpenPRs(ctx context.Context, r config.Repo) ([]github.PR, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return f.fakeFetcher.FetchOpenPRs(ctx, r)
}

func TestRefreshSurvivesAbortedRequest(t *testing.T) {
	f := &ctxFetcher{fakeFetcher{viewer: "me"}}
	f.set(nil, map[string][]github.PR{"o/r": {wpr(1, "x")}})
	s := NewStore(oneRepoCfg(), f, nil, fixedNow)
	h := Handler(s, slog.New(slog.DiscardHandler))
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // the browser went away before the refresh ran
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/refresh", nil)
	h.ServeHTTP(httptest.NewRecorder(), req)
	if snap := s.Snapshot(); len(snap.Errors) != 0 || len(snap.Rows) != 1 {
		t.Fatalf("errors = %v, rows = %d", snap.Errors, len(snap.Rows))
	}
}

// A CLA or CI check that never reported sorts with the failures, ahead of
// pending and passing.
func TestStatusKeyGroupsNoneWithFail(t *testing.T) {
	key, ok := funcs["statusKey"].(func(derive.Status) int)
	if !ok {
		t.Fatal("statusKey has an unexpected type")
	}
	if key(derive.StatusNone) != key(derive.StatusFail) {
		t.Errorf("none = %d, fail = %d; want equal", key(derive.StatusNone), key(derive.StatusFail))
	}
	if !(key(derive.StatusFail) < key(derive.StatusPending) && key(derive.StatusPending) < key(derive.StatusPass)) {
		t.Error("want fail < pending < pass")
	}
}

func TestPageLLMColumn(t *testing.T) {
	p := wpr(1, "x")
	src := &fakeSource{
		byPR: map[reviews.PRKey][]reviews.Review{
			{Host: "github.com", Owner: "O", Repo: "R", Number: 1}: {{
				Engine: "claude", Persona: "security", PersonaRev: "old", HeadSHA: "c2",
				Verdict: reviews.Red, Truncated: true, CreatedAt: time.Unix(1, 0),
				Summary: "<script>alert(1)</script>", Details: "<script>alert(1)</script>\nline two",
			}},
		},
		revs: map[string]string{"security": "new"},
	}
	f := &fakeFetcher{viewer: "me"}
	f.set(nil, map[string][]github.PR{"o/r": {p}})
	s := NewStore(oneRepoCfg(), f, src, fixedNow)
	s.Refresh(t.Context())
	body := getPage(t, Handler(s, slog.New(slog.DiscardHandler)))

	if !strings.Contains(body, `<th data-k="llm" data-type="num"><span>my LLMs</span>`) {
		t.Error("no my LLMs header")
	}
	if !strings.Contains(body, `data-sort-llm="4"`) { // the only review is stale
		t.Error("no llm sort key")
	}
	button := regexp.MustCompile(`<button type="button" class="pill r stale" data-detail="d-l-0-0"[^>]*title="&lt;script&gt;alert\(1\)&lt;/script&gt;"[^>]*>claude·security`)
	if !button.MatchString(body) {
		t.Error("no review button")
	}
	for _, mark := range []string{">changed<", ">truncated<"} {
		if !strings.Contains(body, mark) {
			t.Errorf("no %s marker", mark)
		}
	}
	detail := regexp.MustCompile(`<tr class="llm-detail" data-for="0" data-draft="false" id="d-l-0-0" hidden><td colspan="8">`)
	if !detail.MatchString(body) {
		t.Error("no hidden detail row in the lanes view")
	}
	if !strings.Contains(body, `id="d-f-0-0" hidden`) {
		t.Error("no hidden detail row in the flat view")
	}
	if !strings.Contains(body, "<pre>&lt;script&gt;alert(1)&lt;/script&gt;\nline two</pre>") {
		t.Error("details not escaped in a pre")
	}
	if strings.Contains(body, "<script>alert") {
		t.Error("raw script in page")
	}
}

func TestPageNoLLMColumn(t *testing.T) {
	h, _ := pageFor(t, oneRepoCfg(), nil, wpr(1, "x"))
	body := getPage(t, h)
	if strings.Contains(body, "my LLMs") || strings.Contains(body, "llm-detail") {
		t.Error("LLM column present without a review source")
	}
}

func TestPageCopilotStale(t *testing.T) {
	p := wpr(1, "x")
	p.Reviews = []github.Review{{Author: "copilot", State: "COMMENTED", CommitSHA: "c1", URL: "u", Body: "### 🟡 Some comments"}}
	h, _ := pageFor(t, oneRepoCfg(), nil, p)
	body := getPage(t, h)
	if !regexp.MustCompile(`class="pill y stale"[^>]*>[^<]*</a><br><span class="sub">2 commits since</span>`).MatchString(body) {
		t.Error("stale copilot pill lacks its commits-since line")
	}
}

func TestPageCopilotStaleSortsAsNeedsReview(t *testing.T) {
	yellow := func(n int, sha string) github.PR {
		p := wpr(n, "x")
		p.Reviews = []github.Review{{Author: "copilot", State: "COMMENTED", CommitSHA: sha, URL: "u", Body: "### 🟡 Some comments"}}
		return p
	}
	h, _ := pageFor(t, oneRepoCfg(), nil, yellow(1, "c3"), yellow(2, "c1"), wpr(3, "x"))
	body := getPage(t, h)
	for n, want := range map[int]string{1: "1", 2: "5", 3: "5"} {
		re := regexp.MustCompile(`data-sort-pr="` + itoa(n) + `"[^>]*data-sort-copilot="` + want + `"`)
		if !re.MatchString(body) {
			t.Errorf("PR %d: want copilot sort key %s", n, want)
		}
	}
}

func TestPageMilestone(t *testing.T) {
	a := wpr(1, "x")
	a.Milestone = github.Milestone{Title: "5.22.0", URL: "https://github.com/o/r/milestone/7", DueOn: time.Date(2027, 1, 15, 8, 0, 0, 0, time.UTC)}
	b := wpr(2, "x")
	b.Milestone = github.Milestone{Title: "someday", URL: "https://github.com/o/r/milestone/8"}
	h, _ := pageFor(t, oneRepoCfg(), nil, a, b, wpr(3, "x"))
	body := getPage(t, h)
	for _, want := range []string{
		`<a class="pill n" href="https://github.com/o/r/milestone/7" title="milestone 5.22.0, due 2027-01-15">⚑ 5.22.0</a>`,
		`<a class="pill n" href="https://github.com/o/r/milestone/8" title="milestone someday">⚑ someday</a>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if c := strings.Count(body, "⚑"); c != 4 { // PRs 1 and 2, in both the lane and the flat view
		t.Errorf("milestone marks = %d, want 4", c)
	}
}

func TestPageFlatLaneColumn(t *testing.T) {
	newPR := wpr(1, "x")
	pushed := wpr(2, "y")
	pushed.Reviews = []github.Review{{Author: "me", State: "COMMENTED", CommitSHA: "c1"}}
	h, _ := pageFor(t, oneRepoCfg(), nil, newPR, pushed)
	body := getPage(t, h)
	lanes, flat, ok := strings.Cut(body, `id="flat-view"`)
	if !ok {
		t.Fatal("no flat-view")
	}
	if strings.Contains(lanes, `data-k="lane"`) || strings.Contains(lanes, "data-sort-lane") {
		t.Error("swimlanes view has a lane column")
	}
	if !regexp.MustCompile(`<th data-k="age"[^\n]*</th>\s*<th data-k="lane"`).MatchString(flat) {
		t.Error("flat lane header does not follow age")
	}
	for _, want := range []string{
		`data-sort-pr="1"[^>]*data-sort-lane="4"`,
		`data-sort-pr="2"[^>]*data-sort-lane="1"`,
		`<td class="age[^"]*">[^<]*</td>\s*<td class="status"><span class="pill n" title="Not yet looked at: you haven&#39;t reviewed">new</span></td>`,
		`<td class="age[^"]*">[^<]*</td>\s*<td class="status"><span class="pill b" title="Author pushed since your review: your review is on an older commit">re-review</span></td>`,
	} {
		if !regexp.MustCompile(want).MatchString(flat) {
			t.Errorf("flat view lacks %s", want)
		}
	}
}

// Two PRs opened the same day show the same whole-day age, but must still
// sort by when they were opened rather than tie.
func TestPageAgeSortsWithinADay(t *testing.T) {
	older, newer := wpr(1, "x"), wpr(2, "x")
	older.CreatedAt = fixedNow().Add(-30 * time.Hour)
	newer.CreatedAt = fixedNow().Add(-26 * time.Hour)
	h, _ := pageFor(t, oneRepoCfg(), nil, older, newer)
	body := getPage(t, h)
	key := func(n int) int64 {
		m := regexp.MustCompile(`data-sort-pr="` + itoa(n) + `"[^>]*data-sort-age="(-?\d+)"`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("PR %d: no age sort key", n)
		}
		v, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if !(key(2) < key(1)) {
		t.Errorf("newer key %d, older key %d; want newer < older", key(2), key(1))
	}
}
