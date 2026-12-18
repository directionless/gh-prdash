# prdash Phase 1 Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A local web page (`prdash`) that lists open PRs across configured GitHub repos, showing each one's state relative to the viewer: their review, other people's reviews, Copilot's verdict, CLA and CI. It has optional swimlanes and sortable columns.

**Architecture:** One Go binary. `pkg/github` fetches open PRs over GraphQL with the viewer's `gh` token. `pkg/derive` turns them into display rows (review states, staleness, lanes). `pkg/web` holds an in-memory snapshot, refreshes it on a timer, and serves one server-rendered page. Small vanilla JS handles sorting, the swimlane toggle, collapsing lanes, and the drafts filter by moving and hiding DOM rows the server already rendered. It never builds HTML from data.

**Tech Stack:** Go (stdlib only, plus `github.com/prometheus/common/version` from the skeleton), `html/template`, `embed`, vanilla JS/CSS. Repo tooling comes from the go-projects and repo-conventions skeletons.

**Spec:** `docs/superpowers/specs/2026-12-18-pr-review-dashboard-design.md`. Visual reference: `mockups/columns-v3.html`.

## Global Constraints

- Module `github.com/directionless/osquery-review-dashboard`. Binary and command dir: `prdash` (`cmd/prdash`).
- No third-party modules beyond the skeleton's `github.com/prometheus/common`. depguard allowlist = `$gostd`, this module, `github.com/prometheus/common`. Drop `client_golang`, `pkg/metrics`, the `Dockerfile` and the image steps in `release.yml` (this is a local tool, not a service).
- Flags, not subcommands: `-config FILE`, `-check-config` (prints `config ok`), `-version`, `-debug`, `-no-open`. `main` is `os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))`.
- The server binds to a loopback address only. Config validation rejects a non-loopback `listen`.
- No stored secrets. The token comes from `GH_TOKEN`, then `GITHUB_TOKEN`, then `gh auth token --hostname github.com`. The token is never logged (`-debug` redacts `Authorization`).
- Nothing hardcodes osquery or a user. Repos come from config, and the viewer is the token's `viewer.login`.
- All PR-derived text (titles, logins, review bodies) reaches the browser only through `html/template` escaping. JS never assigns data to `innerHTML`.
- Read-only toward GitHub: queries only, no mutations.
- Logging via `log/slog`. No `fmt.Print*` (forbidigo).

**My calls, which differ from the spec text (flag them in review):**
- `gh auth token` + stdlib `net/http` instead of `go-gh`, to avoid a third-party dependency. It honours `GH_TOKEN` the same way.
- The config is JSON (`~/.config/prdash/config.json`, or `$XDG_CONFIG_HOME/prdash/config.json`), not YAML, because stdlib has no YAML parser.
- No htmx. Refresh is a POST plus a redirect, and the rest is ~150 lines of vanilla JS.
- The command is `prdash`, not `gh prdash serve`. Packaging it as a gh extension needs a repo named `gh-*`, so that's deferred.
- The **Ready to merge** lane also requires the CLA not to be missing.

## Review Focus

1. **A hostile PR title or login** (`<script>`, `"><img onerror>`), which is likely with LLM-generated PRs. It must render as inert text. Test in Task 8.
2. **The viewer approved, then replied in a review thread.** GitHub records the reply as a new COMMENTED review. The viewer must still show as *approved*. Test in Task 5.
3. **Force-push after the viewer's review.** The reviewed SHA is no longer in the PR's commit list. The review must show as stale with an unknown push count and land in *Author pushed since your review*, not *Not yet looked at*. Test in Task 5.
4. **One repo fails** (typo, 404, rate limit, expired token). The other repos must still show, with a visible error naming the repo, and that repo keeps its last good data. Test in Task 7.
5. **Deleted ("ghost") users.** A null `author` on a PR or review must render as `ghost` and not panic. Test in Task 3.

---

## File structure

```
cmd/prdash/main.go           flags, wiring, open browser
cmd/prdash/main_test.go
pkg/buildinfo/               from skeleton, unchanged
pkg/debuglog/                from skeleton, unchanged
pkg/config/config.go         Config, Load, DefaultPath, Validate
pkg/github/token.go          Token
pkg/github/client.go         Client, Viewer, FetchOpenPRs (pagination)
pkg/github/query.go          GraphQL query text + wire types -> PR
pkg/github/types.go          PR, Review, Check, CheckState
pkg/github/testdata/*.json   canned GraphQL responses
pkg/derive/checks.go         CLA + CI status
pkg/derive/reviews.go        latest review per person, staleness, Copilot
pkg/derive/copilot.go        ParseCopilotVerdict
pkg/derive/testdata/copilot/ real Copilot review bodies
pkg/derive/rows.go           Lane, Row, BuildRows
pkg/web/snapshot.go          Store: refresh, per-repo errors, last-good data
pkg/web/server.go            Handler: GET /, POST /refresh, static
pkg/web/templates/page.html.tmpl
pkg/web/static/app.js, app.css
config.example.json
```

---

### Task 1: Scaffold from the skeleton

**Files:**
- Create: everything from `~/.claude/skills/go-projects/skeleton` and `~/.claude/skills/repo-conventions/skeleton` (`.githooks`, `scripts/guard`), with `__NAME__` replaced as follows: binary/cmd = `prdash`, module = `github.com/directionless/osquery-review-dashboard`, Makefile `BINARY := prdash`, `PKG := ./cmd/prdash`.
- Delete: `pkg/metrics`, `Dockerfile`, the image target and IMAGE var in the Makefile, the image steps and `packages: write` in `release.yml`, the `/metrics` route and `TestMetrics`.
- Modify: `.gitignore` (add `/prdash`, `config.json`), `scripts/guard` ADAPT block, README.md.

**Interfaces:**
- Produces: `run(args []string, stdout, stderr io.Writer) int` in `cmd/prdash/main.go`. For now it supports only `-version` and `-debug`. Later tasks add flags.

- [ ] **Step 1: Copy and rename** following the skeleton README's command block, adjusted for the existing repo (no `git init`; keep `README.md`, `docs/`, `mockups/`). Run `go mod init github.com/directionless/osquery-review-dashboard`, `go get github.com/prometheus/common@v0.72.0`, then `go mod tidy`. Check for newer pins as the skeleton README says.
- [ ] **Step 2: Strip the service parts** listed under Delete. Leave `main.go` with `-version`, `-debug`, and a `run` that returns 0 after parsing (the server comes in Task 9). Set the depguard allowlist to `$gostd`, `github.com/directionless/osquery-review-dashboard`, `github.com/prometheus/common`.
- [ ] **Step 3: Guard ADAPT block**: fail on GitHub tokens in the index, matching `gh[pousr]_[A-Za-z0-9]{36}` and `github_pat_[A-Za-z0-9_]{22,}`, with the message `guard: GitHub token above; tokens come from gh or GH_TOKEN, never git`.
- [ ] **Step 4: README**: one paragraph saying what prdash is, `make build && ./prdash -config ...`, and a pointer to the spec.
- [ ] **Step 5: Verify**. Run `make hooks && make check`. Expected: lint, workflows, guard, test and vuln all pass. Run `make build && ./prdash -version`. Expected output: `prdash dev (revision …)` or similar, matching the skeleton format.
- [ ] **Step 6: Commit** by staging the files by name, with message `Start from the go-projects skeleton`.

---

### Task 2: Config

**Files:**
- Create: `pkg/config/config.go`, `pkg/config/config_test.go`, `config.example.json`

**Interfaces:**
- Produces:
```go
type Repo struct {
    Owner, Name string // parsed from "owner/name"
    CLACheck *regexp.Regexp // nil = no CLA column for this repo
}
type Config struct {
    Repos          []Repo
    CopilotLogin   string        // default "copilot-pull-request-reviewer"; compared with any "[bot]" suffix stripped
    IgnoreLogins   []string      // extra bot/human logins to drop from "others"
    Listen         string        // default "127.0.0.1:8765"
    RefreshEvery   time.Duration // default 5m; JSON "refresh_minutes"
}
func Load(path string) (*Config, error)   // read + parse + defaults + Validate
func DefaultPath() (string, error)        // $XDG_CONFIG_HOME/prdash/config.json, else ~/.config/prdash/config.json
func (r Repo) String() string             // "owner/name"
```
JSON shape:
```json
{ "repos": [{"repo": "osquery/osquery", "cla_check": "^EasyCLA$"}],
  "copilot_login": "copilot-pull-request-reviewer",
  "ignore_logins": ["dependabot"], "listen": "127.0.0.1:8765", "refresh_minutes": 5 }
```

- [ ] **Step 1: Write failing tests** in `config_test.go` (write the files with `t.TempDir()`):
  - `TestLoadDefaults`: minimal `{"repos":[{"repo":"a/b"}]}`. Expect Listen `127.0.0.1:8765`, RefreshEvery `5*time.Minute`, CopilotLogin `copilot-pull-request-reviewer`, Repos[0].String() `a/b`, CLACheck nil.
  - `TestLoadRejects` (table): no repos; `"repo":"noslash"`; `"repo":"a/b/c"`; bad regexp in cla_check; `"listen":"0.0.0.0:8765"`; `"listen":":8765"`; `refresh_minutes: 0`; unknown field (`DisallowUnknownFields`). Each must return an error that names the problem.
  - `TestLoadAcceptsLoopback`: `127.0.0.1:9000`, `[::1]:9000` and `localhost:9000` all pass.
  - `TestExampleConfigLoads`: `Load("../../config.example.json")` succeeds.
- [ ] **Step 2: Run** `go test ./pkg/config/`. Expected: FAIL (undefined: Load).
- [ ] **Step 3: Implement** `Load`, `DefaultPath`, `String`, and write `config.example.json` with the shape above. Loopback check: `net.SplitHostPort`, then the host is `localhost` or `net.ParseIP(host).IsLoopback()`.
- [ ] **Step 4: Run** `go test ./pkg/config/`. Expected: PASS.
- [ ] **Step 5: Commit** `config: load and validate repo list`.

---

### Task 3: GitHub client and fetch

**Files:**
- Create: `pkg/github/types.go`, `token.go`, `client.go`, `query.go`, `client_test.go`, `token_test.go`, `testdata/page1.json`, `testdata/page2.json`, `testdata/viewer.json`

**Interfaces:**
- Consumes: `config.Repo` (Task 2).
- Produces:
```go
type CheckState int // CheckPass, CheckFail, CheckPending, CheckNeutral
type Check  struct { Name string; State CheckState }
type Review struct {
    Author      string    // "ghost" when null
    IsBot       bool      // author __typename == "Bot"
    State       string    // APPROVED | CHANGES_REQUESTED | COMMENTED | DISMISSED (PENDING dropped here)
    CommitSHA   string
    Body        string
    URL         string
    SubmittedAt time.Time
}
type PR struct {
    Repo           string // "owner/name"
    Number         int
    Title, URL     string
    Author         string // "ghost" when null
    CreatedAt      time.Time
    IsDraft        bool
    Additions, Deletions int
    HeadSHA        string
    ReviewDecision string   // "" when null
    CommitSHAs     []string // last 100 commit oids, oldest first
    Reviews        []Review // oldest first
    Checks         []Check
}
func Token(ctx context.Context, getenv func(string) string, ghPath string) (string, error)
type Client struct { /* endpoint, token, *http.Client */ }
func NewClient(endpoint, token string, hc *http.Client) *Client // endpoint "https://api.github.com/graphql"
func (c *Client) Viewer(ctx context.Context) (string, error)
func (c *Client) FetchOpenPRs(ctx context.Context, repo config.Repo) ([]PR, error)
```

GraphQL (per page, `first: 50`, `after: $cursor`, `states: OPEN`, order `CREATED_AT ASC`): `number title url createdAt isDraft additions deletions reviewDecision headRefOid author{login}`, `commits(last:100){nodes{commit{oid}}}`, `reviews(last:100){nodes{author{login __typename} state body url submittedAt commit{oid}}}`, and the last commit's `statusCheckRollup{contexts(first:100){nodes{__typename ... on CheckRun{name status conclusion} ... on StatusContext{context state}}}}`, plus `pageInfo{hasNextPage endCursor}`. Map check states as follows. CheckRun: status != COMPLETED → Pending. Conclusion SUCCESS → Pass, NEUTRAL/SKIPPED → Neutral, anything else → Fail. StatusContext: SUCCESS → Pass, PENDING/EXPECTED → Pending, ERROR/FAILURE → Fail.

- [ ] **Step 1: Write failing tests**:
  - `TestTokenPrefersEnv`: `GH_TOKEN` is used over `GITHUB_TOKEN`, and `GITHUB_TOKEN` is used when `GH_TOKEN` is empty. Neither case runs `gh`: pass `ghPath` = a nonexistent path.
  - `TestTokenFromGh`: `ghPath` = a script in `t.TempDir()` that echoes `tok123`. Expect `tok123`, trimmed.
  - `TestTokenMissing`: no env, a gh that exits 1. The error mentions `gh auth login`.
  - `TestFetchPaginates`: an httptest server serves `page1.json` (hasNextPage true, endCursor `c1`) and then `page2.json`. Assert the second request's variables include `"cursor":"c1"`, the result has len = sum of both pages, and the `Authorization: bearer <token>` header is set.
  - `TestFetchMapsFields`: from `page1.json`, one PR has every field checked (Repo `o/r`, HeadSHA, ReviewDecision `""` for null, CommitSHAs order, review order, one CheckRun in progress → Pending, one StatusContext FAILURE → Fail). PENDING reviews are dropped.
  - `TestFetchGhostAuthor` *(Review Focus 5)*: a PR and a review with `"author": null` map to Author `ghost`.
  - `TestFetchGraphQLError`: the server returns 200 with `{"errors":[{"message":"Could not resolve to a Repository"}]}`. The error contains that message and the repo name. HTTP 401 → the error mentions authentication.
  - `TestViewer`: `viewer.json` → `"octocat"`.
- [ ] **Step 2: Run** `go test ./pkg/github/`. Expected: FAIL.
- [ ] **Step 3: Implement** the types, `Token` (exec with `exec.CommandContext(ctx, ghPath, "auth", "token", "--hostname", "github.com")`), `NewClient`, `Viewer`, `FetchOpenPRs`. Hand-write the fixtures so they match the query shape.
- [ ] **Step 4: Run** `go test ./pkg/github/`. Expected: PASS.
- [ ] **Step 5: Commit** `github: fetch open PRs over GraphQL`.

---

### Task 4: Copilot verdict parser

**Files:**
- Create: `pkg/derive/copilot.go`, `pkg/derive/copilot_test.go`
- Already present (collected 2026-12-18 from osquery/osquery via the public REST API): `pkg/derive/testdata/copilot/*.md`. Each filename prefix is the expected verdict: `green-*`, `yellow-*`, `blue-*`, `failed-*`.

Observed format: Copilot reviews are posted by `copilot-pull-request-reviewer[bot]`, always with state COMMENTED. A real review starts with `<!-- ccr-overview-v2 -->` and then a heading line:
- `### 🟢 Approval recommended` → green
- `### 🟡 Changes recommended` → yellow
- `### 🔵 Needs a closer look` → blue
- `🔴` was not observed, but map a `### 🔴 …` heading to red in case it appears.

A failed attempt has a body starting `Copilot was unable to review this pull request` (quota) or `Copilot encountered an error and was unable to review` (error). A PR often has a real verdict followed by failed attempts.

**Interfaces:**
- Produces:
```go
type Verdict int // VerdictNone (no Copilot review), VerdictGreen, VerdictYellow, VerdictBlue, VerdictRed, VerdictFailed, VerdictUnknown
func ParseCopilotVerdict(body string) Verdict // never VerdictNone
func (v Verdict) String() string             // "none","green","yellow","blue","red","failed","unknown"
```

- [ ] **Step 1: Write the failing tests.** `TestParseCopilotVerdictFixtures`: for each file in `testdata/copilot`, expect the verdict named by the filename prefix. `TestParseCopilotVerdictSynthetic` (table): `"<!-- ccr-overview-v2 -->\n\n### 🔴 Something"` → red. `""` → unknown. `"LGTM"` → unknown. `"<!-- ccr-overview-v2 -->\n\n### 🟣 New thing"` → unknown.
- [ ] **Step 2: Run** `go test ./pkg/derive/ -run Copilot`. Expected: FAIL.
- [ ] **Step 3: Implement** `ParseCopilotVerdict`. Match the first line that starts with `### ` and map the emoji right after it. Match the two failure prefixes. Anything else is unknown.
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `derive: parse Copilot review verdict`.

---

### Task 5: Review states and staleness

**Files:**
- Create: `pkg/derive/reviews.go`, `pkg/derive/reviews_test.go`

**Interfaces:**
- Consumes: `github.PR`, `github.Review` (Task 3), `Verdict`, `ParseCopilotVerdict` (Task 4).
- Produces:
```go
type ReviewState string // "approved","changes","commented","dismissed",""(none)
type PersonReview struct {
    Login       string
    State       ReviewState
    Stale       bool // latest review of any kind is not on HeadSHA
    PushesSince int  // commits after the reviewed SHA; -1 = unknown (SHA not in CommitSHAs, e.g. force-push)
    URL         string
}
type CopilotReview struct {
    Verdict      Verdict // latest non-failed verdict; VerdictNone when Copilot never produced one
    Stale        bool    // that verdict's review is not on HeadSHA
    URL          string  // that verdict's review
    LastFailed   bool    // Copilot's most recent attempt (any SHA) was VerdictFailed: worth re-requesting
}
type Reviews struct {
    Viewer  PersonReview   // State "" when the viewer never reviewed
    Others  []PersonReview // humans except viewer, PR author, bots, ignored logins; sorted by Login
    Copilot CopilotReview  // Verdict VerdictNone when absent
}
func SummarizeReviews(pr github.PR, viewer, copilotLogin string, ignore []string) Reviews
```
Rules (the reasoning, for the implementer):
- A person's **State** is their latest APPROVED / CHANGES_REQUESTED / DISMISSED review if they have one, else COMMENTED if they have any. A thread reply after an approval doesn't erase the approval.
- **Stale / PushesSince** comes from the person's latest review of *any* state. `PushesSince = len(CommitSHAs) - 1 - index(reviewedSHA)`. If the SHA isn't found, it's -1 and Stale is true.
- Copilot: Verdict is its latest review whose parsed verdict isn't `VerdictFailed`. `LastFailed` is true when its very latest review is `VerdictFailed`. With only failed attempts, Verdict is `VerdictNone` and LastFailed is true.
- Copilot is matched by login with any `[bot]` suffix stripped from both sides.
- Logins are compared case-insensitively.

- [ ] **Step 1: Write failing tests** (table-driven, built from `github.PR` literals):
  - `TestViewerApprovedThenReplied` *(Review Focus 2)*: APPROVED@h then COMMENTED@h → Viewer.State `approved`, Stale false.
  - `TestViewerStaleCount`: CommitSHAs `[a b c]`, head `c`, viewer reviewed at `a` → Stale true, PushesSince 2.
  - `TestViewerForcePushed` *(Review Focus 3)*: reviewed SHA `zzz` not in CommitSHAs → Stale true, PushesSince -1.
  - `TestViewerNeverReviewed`: State `""`.
  - `TestDismissedKeepsHistory`: APPROVED@a later DISMISSED@a, head c → State `dismissed`, Stale true.
  - `TestOthersFiltering`: the reviews come from the viewer, the PR author (a COMMENTED reply), a Bot, an ignored login, a Copilot login, and two humans (`bob` APPROVED, `Alice` COMMENTED). Others = `[Alice commented, bob approved]`.
  - `TestCopilotLatest`: green@a then yellow@c (head c) → yellow, not stale. No Copilot review → VerdictNone, LastFailed false.
  - `TestCopilotFailedAfterVerdict`: yellow@c then two quota failures → Verdict yellow, LastFailed true. Only failures → VerdictNone, LastFailed true.
  - `TestCopilotBotSuffix`: review author `copilot-pull-request-reviewer[bot]` with config login `copilot-pull-request-reviewer` is recognized as Copilot, and vice versa.
- [ ] **Step 2: Run** `go test ./pkg/derive/ -run 'Viewer|Dismissed|Others|Copilot'`. Expected: FAIL.
- [ ] **Step 3: Implement** `SummarizeReviews`.
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `derive: summarize reviews relative to the viewer`.

---

### Task 6: CLA/CI, lanes and rows

**Files:**
- Create: `pkg/derive/checks.go`, `pkg/derive/rows.go`, `pkg/derive/checks_test.go`, `pkg/derive/rows_test.go`

**Interfaces:**
- Consumes: Tasks 2–5.
- Produces:
```go
type Status string // "pass","fail","pending","none"
func CLAStatus(checks []github.Check, pattern *regexp.Regexp) Status // "none" when pattern nil or no match; else fail>pending>pass over matches
func CIStatus(checks []github.Check, pattern *regexp.Regexp) Status  // over checks NOT matching pattern; Neutral ignored; fail>pending>pass; "none" if empty

type Lane string
const (LaneReady Lane = "ready"; LanePushed = "pushed"; LaneWaiting = "waiting";
       LaneApproved = "approved"; LaneNew = "new"; LaneMine = "mine")
var LaneOrder = []Lane{LaneReady, LanePushed, LaneWaiting, LaneApproved, LaneNew, LaneMine}
func (l Lane) Title() string // "Ready to merge", "Author pushed since your review", "Waiting on author", "You approved · waiting on others", "Not yet looked at", "Your PRs"
func (l Lane) Hint() string  // as in mockups/columns-v3.html; "" for mine

type Row struct {
    PR      github.PR
    AgeDays int
    CLA, CI Status
    Reviews Reviews
    Lane    Lane
    DiffURL string // PR.URL + "/files"
}
func BuildRows(prs []github.PR, viewer string, cfgRepos map[string]config.Repo, copilotLogin string, ignore []string, now time.Time) []Row
```
`ChooseLane` order (first match wins), unexported:
1. viewer != "" and PR author == viewer (case-insensitive) → mine
2. Viewer approved, not stale, CI pass, CLA != fail, and (`ReviewDecision == "APPROVED"`, or `ReviewDecision == ""` with ≥1 Other approved) → ready
3. Viewer has any state and Stale → pushed
4. Viewer state changes/commented/dismissed → waiting
5. Viewer approved → approved
6. otherwise → new

Default row order within a lane: CreatedAt ascending (oldest first), then for lane `new`, rows with CLA fail or CI fail move to the end (stable).

- [ ] **Step 1: Write failing tests**:
  - `TestCLAStatus` / `TestCIStatus` (table): nil pattern → CLA none, and the CI rollup covers all checks. The EasyCLA check failing → CLA fail, while CI ignores it. Neutral-only → CI none. One pending among passes → pending.
  - `TestChooseLane` (table, one row per rule plus): approved + `ReviewDecision ""` + no other approval → approved. Approved + CI pending → approved. Approved + CLA fail → approved. Approved but stale → pushed. Viewer is author → mine even when the viewer has reviewed. Viewer `""` and author `""` → not mine.
  - `TestBuildRowsOrder`: three `new` PRs, the oldest with CI fail → order is [2nd oldest, newest, oldest]. AgeDays computed from `now`. DiffURL ends `/files`.
- [ ] **Step 2: Run** `go test ./pkg/derive/`. Expected: FAIL.
- [ ] **Step 3: Implement.**
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `derive: CLA/CI status, lanes and rows`.

---

### Task 7: Snapshot store and refresh

**Files:**
- Create: `pkg/web/snapshot.go`, `pkg/web/snapshot_test.go`

**Interfaces:**
- Consumes: `config.Config`, `derive.BuildRows`, `github.PR`.
- Produces:
```go
type Fetcher interface {
    Viewer(ctx context.Context) (string, error)
    FetchOpenPRs(ctx context.Context, repo config.Repo) ([]github.PR, error)
}
type Snapshot struct {
    Viewer    string
    Rows      []derive.Row
    FetchedAt time.Time
    Errors    []string // "owner/name: <err>"; also viewer lookup failure
}
type Store struct { /* cfg, fetcher, clock, mu, last-good PRs per repo, current Snapshot */ }
func NewStore(cfg *config.Config, f Fetcher, now func() time.Time) *Store
func (s *Store) Refresh(ctx context.Context)        // fetch all repos concurrently, rebuild
func (s *Store) Snapshot() Snapshot                 // copy, safe for concurrent use
func (s *Store) Run(ctx context.Context)            // Refresh now, then every cfg.RefreshEvery until ctx done
```

- [ ] **Step 1: Write failing tests** with a fake `Fetcher`:
  - `TestRefreshPartialFailure` *(Review Focus 4)*: repo A returns 2 PRs, and repo B returns an error the first time. The snapshot has A's 2 rows and an Errors entry starting with `o/b:`. Then B succeeds with 1 PR and A errors. The snapshot has A's previous 2 rows (last good) + B's 1, and an Errors entry for `o/a`.
  - `TestRefreshViewerFailure`: Viewer errors → Errors is non-empty, and no rows are put in the "mine" lane by accident (viewer is `""`, so the author match must not fire on an empty login).
  - `TestSnapshotConcurrent`: run `Refresh` and `Snapshot` from goroutines under `-race`.
- [ ] **Step 2: Run** `go test -race ./pkg/web/`. Expected: FAIL.
- [ ] **Step 3: Implement.** Keep the viewer from the last successful lookup. Use a per-refresh context timeout of 60s.
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `web: snapshot store with per-repo last-good data`.

---

### Task 8: Page template, static assets and handler

**Files:**
- Create: `pkg/web/server.go`, `pkg/web/server_test.go`, `pkg/web/templates/page.html.tmpl`, `pkg/web/static/app.js`, `pkg/web/static/app.css`

**Interfaces:**
- Consumes: `Store` (Task 7), `derive.LaneOrder`, `Lane.Title/Hint`.
- Produces: `func Handler(s *Store, logger *slog.Logger) http.Handler` with routes `GET /` (page), `POST /refresh` (calls `Refresh`, 303 → `/`), `GET /static/` (embedded), `GET /healthz`.

Page contract (port the look from `mockups/columns-v3.html`, but render **all rows server-side**):
- Header: the viewer login, "refreshed N min ago", a refresh form button, checkboxes `#lanes` (default on) and `#drafts` (default off), and an error banner listing `Snapshot.Errors` when non-empty.
- `<div id="lanes-view">`: one `<section class="l-{{lane}}" data-lane>` per non-empty lane, in `LaneOrder`, each with an `h2` (title, count, hint) and its own `<table>`. The `mine` section has class `collapsed` by default.
- `<div id="flat-view" hidden>`: one table with all rows except `mine`.
- Columns: PR | author | age | CLA | CI | you | others | copilot. The CLA column is omitted if no configured repo has a `cla_check`. The PR cell has a link to `PR.URL`, the `+A −D` link to `DiffURL` (green/red), a draft badge, and a truncated title with a `title=` tooltip. The stale "you" pill is struck through, followed by "N pushes since" or "updated since" when -1. Copilot pill links to its review URL, labelled green/yellow/blue/red/unknown (blue = "closer look"), struck through when stale. A `failed` marker appears beside it (or alone) when LastFailed.
- Each `<tr>` has `data-draft`, and `data-sort-<col>` attributes holding the sort keys from the spec's column table (pr=number, author=lowercased login, age=days, cla/ci: fail=0 pending=1 pass=2 none=3, you: none=-1 changes=0 dismissed=1 commented=2 approved=3, others=count, copilot: red=0 yellow=1 blue=2 unknown=3 green=4 none=5).
- `app.js` only: toggles `#lanes-view`/`#flat-view`, hides `tr[data-draft=true]` unless drafts is checked, collapses sections when an `h2` is clicked, sorts each `tbody` by `data-sort-*` when a `th` is clicked (cycle asc → desc → original order, kept by a `data-idx` attribute), and persists the toggles and collapsed lanes in `localStorage`. No `innerHTML`.

- [ ] **Step 1: Write failing tests** (use the skeleton's `fetch` helper pattern; seed the Store through a fake Fetcher):
  - `TestPageEscapesHostileTitle` *(Review Focus 1)*: a PR titled `<script>alert(1)</script>"><img src=x onerror=y>` by author `<b>x</b>`. The body contains `&lt;script&gt;` and contains neither `<script>alert` nor `<img src=x`.
  - `TestPageLanesAndFlat`: PRs in three lanes → three `<section class="l-` blocks in LaneOrder, and flat-view contains every non-mine PR number once.
  - `TestPageLinks`: contains `href="https://github.com/o/r/pull/7"` and `href="https://github.com/o/r/pull/7/files"` and `+12` `−3`.
  - `TestPageStaleAndErrors`: a viewer review with PushesSince 2 → `2 pushes since`. With -1 → `updated since`. A Snapshot error → the banner text is present.
  - `TestPageNoCLAColumn`: a config with no cla_check → no `>CLA<` header.
  - `TestRefreshRedirects`: POST /refresh → 303, Location `/`, and the fake fetcher has been called again. GET /refresh → 405.
- [ ] **Step 2: Run** `go test ./pkg/web/`. Expected: FAIL.
- [ ] **Step 3: Implement** the handler, template and assets (`//go:embed templates static`). Template funcs are limited to formatting (age, verdict class, pushes-since text).
- [ ] **Step 4: Run.** Expected: PASS.
- [ ] **Step 5: Commit** `web: dashboard page`.

---

### Task 9: Wire up main and run it for real

**Files:**
- Modify: `cmd/prdash/main.go`, `cmd/prdash/main_test.go`, `README.md`

**Interfaces:**
- Consumes: `config.Load/DefaultPath`, `github.Token/NewClient`, `web.NewStore/Handler`, `debuglog.Wrap`.

- [ ] **Step 1: Write failing tests** driving `run`:
  - `TestCheckConfig`: a valid config in `t.TempDir()` → exit 0, stdout `config ok`. An invalid one → exit 1, and stderr names the problem.
  - `TestMissingConfig`: `-config /nonexistent` → exit 1, and stderr mentions `config.example.json`.
  - `TestVersionFlag` (keep the skeleton's).
- [ ] **Step 2: Run** `go test ./cmd/prdash/`. Expected: FAIL.
- [ ] **Step 3: Implement.** `run` loads the config (`-config`, default `DefaultPath()`), handles `-check-config`, gets the token (`exec.LookPath("gh")`, `os.Getenv`), builds the client (wrapping its `http.Client` transport so that with `-debug` it logs outgoing requests with `Authorization` redacted), starts `store.Run` in a goroutine, and serves `Handler` on `cfg.Listen` with the skeleton's timeouts and graceful shutdown. Unless `-no-open`, it opens `http://<listen>/` with `open` (darwin) or `xdg-open` (other), and logs the URL either way.
- [ ] **Step 4: Run** `make check`. Expected: all pass.
- [ ] **Step 5: Manual end-to-end.** Copy `config.example.json` to `~/.config/prdash/config.json` with `osquery/osquery`, run `make build && ./prdash`, and confirm:
  - the page loads within a few seconds, and the PR count matches `gh pr list -R osquery/osquery --limit 500 | wc -l`
  - your own reviewed PRs land in the expected lanes (spot-check 3 against GitHub)
  - the CLA column shows the `EasyCLA` status
  - sorting, the swimlane toggle, drafts, collapse and the ↻ button all work, and the toggles survive a reload
  - the `+A −D` link lands on the diff
  
  Record anything that surprised you in the README under "Known gaps".
- [ ] **Step 6: Commit** `prdash: wire config, GitHub and web server`.
