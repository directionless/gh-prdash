# PR Review Dashboard — Design

Date: 2026-12-18
Working name: `prdash` (installed as a `gh` extension: `gh prdash`)

## Intent

The flood of LLM-generated PRs to osquery is more than the GitHub web UI can
keep track of. GitHub's dashboard hides the thing a reviewer most needs:
**where they left off**. Did I approve this? Did someone else? Did I only
comment? Has the author pushed since I looked? This tool shows every open PR
in the watched repos with its state *relative to the viewer*, so a reviewer
sitting at a laptop can tell at a glance what is ready to merge, what needs
another look, and what hasn't been touched yet.

A second goal is to make room for private LLM reviews (Claude, OpenAI, local
models) that the reviewer doesn't yet trust enough to post publicly. These
reviews may eventually be produced automatically by an agent running on the
reviewer's k8s cluster.

## Goals

- One page listing open PRs across a configured list of repos. The core is
  the per-PR display: at a glance, what the viewer's last review was and who
  else has approved.
- Per PR: author, age, CLA status, CI status, the viewer's own review state,
  other people's review states, Copilot's traffic-light verdict, and private
  LLM verdicts.
- Optional swimlanes that group PRs by presumed next step. They can be
  switched off.
- Sortable columns.
- One click to open a PR on GitHub, and one click to go straight to its diff.
- No stored secrets in the local UI: it uses the user's existing `gh` login.
- Generic: nothing hardcodes osquery or a particular user. Repos come from
  config. "Viewer" means whoever's `gh` token is in use.

## Non-goals (for now)

- Posting anything to GitHub. The UI is read-only in v1.
- Automated actions (a canned CLA reply, nudging Copilot, "review this now").
  These are planned later, and the design leaves room for them.
- Private notes, snoozing, or "waiting on discussion" markers. These were
  raised but not decided. If they come back, they go in the same private store.
- A hosted or multi-user service.

## Anti-goals (failure even if it works)

- Leaking private LLM reviews into public GitHub.
- Requiring a long-lived, privileged GitHub token anywhere.
- Becoming a slower, worse GitHub UI. The page has to beat the GitHub
  dashboard at "where did I leave off", or it has no point.

## Architecture

Three parts share one Go core.

| Part | Required? | Where it runs | Credentials |
|------|-----------|---------------|-------------|
| **Local web UI** (`gh prdash serve`) | Yes | Laptop, localhost | User's `gh` token, via `go-gh` |
| **Private review store** (git repo) | Optional | Self-hosted Forgejo | UI reads a local clone. Agent writes using its k8s namespace permissions |
| **Review agent** | Optional, later | k8s cluster | A fine-grained GitHub token with no permissions, needed only to get past rate limits (GraphQL requires auth even for public data). Plus Forgejo write access |

Core packages (names are the builder's call):

- **config**: loads the repo list and settings.
- **github fetch**: one paginated GraphQL query per repo for open PRs.
- **derive**: turns raw PR data plus the viewer's login plus store contents into
  a per-PR view model (bucket, badges, cells).
- **store reader**: reads LLM reviews from a local clone of the store repo.

The agent will later reuse config, fetch and store, adding a writer and the
reviewer runners.

## Data from GitHub

Per open PR, from GraphQL: number, title, URL, author login, `createdAt`,
`additions`, `deletions`,
`isDraft`, head commit SHA, `reviewDecision`, check rollup (the status of each
check and status context), and reviews. For each reviewer, the reviews give
their latest state and the commit SHA it was submitted against, along with the
body of Copilot's review.

- **CLA:** a check or status context whose name matches a per-repo configured
  pattern (osquery: the commit status `EasyCLA`, confirmed). It shows as its
  own badge, separate from the rest of CI. If no pattern is configured, the
  CLA badge is hidden.
- **CI:** the rollup over all checks except the CLA check: green, red, or
  pending.
- **Copilot:** reviews by `copilot-pull-request-reviewer[bot]` (configurable;
  compared without the `[bot]` suffix). Reviews are always COMMENTED. The
  verdict is the heading after `<!-- ccr-overview-v2 -->`: 🟢 Approval
  recommended, 🟡 Changes recommended, 🔵 Needs a closer look (and 🔴 if it ever
  appears). Copilot often fails ("unable to review… insufficient remaining
  quota", "encountered an error"), frequently after a real verdict. The cell
  shows the latest real verdict, plus a "failed" marker when the most recent
  attempt failed. That marker is the hook for the later "nudge Copilot"
  action. Real bodies are kept as test fixtures.
- **Other reviewers:** each non-viewer, non-bot reviewer's latest review state
  (approved / changes requested / commented), shown as a list in one cell.
  Bots other than Copilot are ignored. The bot list is configurable.

## Swimlanes (optional grouping by presumed next step)

The core of the page is the per-PR row. Swimlanes are an overlay on top of
it, switched on and off from the header (default on; the choice is remembered
in the URL or local storage). When on, each lane is its own visually distinct
section with a large heading, a one-line hint, and its own table header. When
off, the page is one flat table. Your own PRs are left out of the flat view.

Each PR lands in exactly one lane, evaluated in this order:

1. **Ready to merge:** the viewer's latest review is APPROVED on the current
   head SHA, `reviewDecision == APPROVED` (or, when the repo has no branch
   protection and `reviewDecision` is null, at least one other non-bot
   approval), and CI is green. *(My call: lean on `reviewDecision` so the
   repo's own rules decide what counts as "someone else approved".)*
2. **Author pushed since your review:** the viewer has reviewed in any state,
   but the head SHA differs from the SHA of the viewer's latest review. Show
   how many commits it is behind if that's cheap to get.
3. **Waiting on author:** the viewer's latest review is CHANGES_REQUESTED or
   COMMENTED on the current head.
4. **You approved, waiting on others:** the viewer approved the current head,
   but it isn't ready (no second approval, or CI isn't green). *(My call: the
   earlier sketch had no home for this case.)*
5. **Not yet looked at:** the viewer has never reviewed. Sorted oldest first,
   with PRs that have a red CLA or red CI sorted to the bottom.

Default sort within lanes: oldest first. Lanes can be collapsed.

*My calls:* CLA/CI failures are badges, not a separate "blocked" lane, so a
blocked PR still shows where you left off. Drafts are hidden by default, with
a toggle. A PR authored by the viewer goes in its own collapsed lane at the
bottom.

## Page layout

Server-rendered HTML (`html/template`) with a little htmx. No JS build step.
The reference for layout and feel is `mockups/columns-v3.html`, a throwaway
mockup with made-up data, and the starting point for the real page.

Columns, in order:

| Column | Content | Sort key |
|--------|---------|----------|
| PR | `repo#number` link to the PR, plus the line counts in GitHub style (`+123 −45`, green/red) as a link straight to its files-changed view (`/pull/N/files`). The title is truncated on a second line (about 240px wide, full title on hover). Draft badge | number |
| author | login | name |
| age | days since opened, highlighted after 14 days | age |
| CLA | signed / missing pill | missing first |
| CI | passing / failing / pending pill | failing first |
| you | viewer's latest review state. Struck through, with "N pushes since," if stale | state |
| others | pill per other human reviewer, coloured by state | count |
| copilot | traffic-light pill | verdict |
| my LLMs | pill per reviewer·persona, coloured by verdict. Stale ones struck through | worst verdict |

- Reviews are **split into separate columns** (you / others / copilot / LLMs),
  but every column uses the same pill style. Split was chosen over a single
  merged "reviews" column because it can be sorted by "my review," and it's
  easy to scan or act on all the Copilot verdicts at once. One column looked
  cleaner but was harder to use.
- Click a column header to sort: ascending → descending → off. With lanes on,
  rows sort within each lane. With lanes off, the whole list sorts.
- Clicking an LLM pill expands that review inline below the row, rendered
  from markdown. Clicking it again closes it.
- Refresh: a manual button, plus a configurable auto-refresh interval
  (default 5 min). The last fetch is held in memory. There is no database.
- `gh prdash serve` binds to 127.0.0.1 only and opens the browser.

## Private review store

A git repo, hosted on the user's Forgejo. The UI reads a local clone and runs
`git pull` on refresh if the clone is configured. The store is optional: if
it isn't configured, the LLM column is hidden, along with any future notes
feature that would live in the store.

Layout:

```
reviews/<host>/<owner>/<repo>/<pr-number>/<reviewer>-<persona>-<short-head-sha>.md
personas/<persona>.md      # proposed; see Review agent
```

Each file is markdown with YAML frontmatter:

```yaml
reviewer: claude          # harness/model family, shown in the pill
persona: security         # which review persona/skill was used, shown as claude·security
persona_rev: <git sha>    # version of the persona file used, so you can see if the persona changed since
model: claude-opus-5-5    # free text
head_sha: <full sha>      # commit reviewed; compare to current head to find stale reviews
verdict: green|yellow|red|unknown
created_at: <RFC3339>
```

The body is the review text. The cell shows the latest file for each
(reviewer, persona) pair. Writing to the store is out of scope for the UI
in v1.

## Review agent (later, interface only)

A review is really two things: a **persona** (a skill-like prompt, "review
with X in mind") and a **harness** that runs it. The harness is the part worth
building into the tool. There may be several personas (security, performance,
"is this LLM slop," osquery table conventions...).

A Go daemon on k8s, sharing the core. It polls the configured repos, and for
each open PR and each configured (reviewer, persona) pair with no review on
the current head SHA, it runs that pair and commits the result to the store.
Reviewers are pluggable commands: they get the persona, the PR diff, and
metadata, and return markdown with a verdict. That covers claude, openai, and
local models the same way. It needs no GitHub write access.

*Proposal, to settle in the agent's design pass:* personas live in the store
repo under `personas/`. Then editing a persona needs no redeploy, and each
review records which version of the persona produced it. The alternative is
keeping them in the target repo (e.g. osquery's own `.github/`), which would
only make sense once they're public. This design doesn't specify the agent
further. It gets its own design pass.

## Config

`~/.config/prdash/config.yaml` (the format is the builder's call). It holds:
the list of repos, the CLA check pattern for each repo, the bot logins (the
Copilot login plus the ones to ignore), the store clone path (optional), the
auto-refresh interval, and the port.

## Phasing

1. UI with GitHub data only: columns, sorting, swimlanes, CLA, CI, reviews,
   Copilot verdict.
2. Store reader: LLM column, inline expansion, stale detection.
3. Agent (separate design).
4. Actions from the UI: CLA canned reply, nudging Copilot, local "review now".

## Approaches considered

- **A. Terminal UI (bubbletea).** Keyboard-first and fast, but list cells get
  cramped, reading long LLM reviews is awkward, and you open the browser to
  review anyway.
- **B. Local web page served by the Go binary — chosen.** Rich cells,
  inline markdown reviews, native links, and room for action buttons later.
  The cost is a small server-rendered frontend.
- **C. Generated static HTML.** Simplest, but there's no refresh and no place
  for actions, so it would be rewritten as B.

Storage for the private LLM reviews: a git repo on Forgejo was chosen over a
database. The cluster can already write there, the agent needs no GitHub
credentials beyond a token with no permissions for rate limits, and the
reviews stay as plain text in case they're posted later.

## Left to the builder

- Package layout, config format, htmx details, styling.
- The exact GraphQL query shape and how pagination is handled.
- Confirming the Copilot bot login, the Copilot verdict format (from real
  fixtures), and the osquery CLA check name.
- Repo tooling (Makefile, hooks, lint, CI), following the user's Go
  project conventions.
