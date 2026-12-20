# `interactive` Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `gh-prdash interactive [-harness claude|codex] [-model M] [-base] <PR>` opens an interactive claude or codex session in the review container, seeded with the PR and its stored reviews, and exports the agent's commits as patches.

**Architecture:** `pkg/engine` gains a second, interactive launch path (its own argv, allowlist check, export wrapper and terminal exec) beside the unchanged review path. A new `pkg/interactive` does the orchestration: reports from the store, throwaway clone, context dir, prompt, run, and the host-side listing of `out/`. `cmd/gh-prdash/interactive.go` wires flags and config.

**Tech Stack:** Go standard library only; Apple `container`; git.

**Spec:** `docs/superpowers/specs/2026-12-19-interactive-design.md`

## Global Constraints

- Standard library only (depguard allowlist in `.golangci.yml`).
- `make check` passes before every commit; commits are `area: summary`, blank line, body, ending with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- `checkArgv` and `checkCodexArgv` in `pkg/engine/safety.go` are not changed.
- The host never runs git (or anything) in the throwaway clone after the container has started, and never executes or parses files in `out/`.
- Never print or log a token's value.
- Only built-in claude/codex engines with `sandbox: container`.
- Grant cap: `interactiveMaxSession = 2 * time.Hour`.
- Container git identity: `prdash interactive <interactive@prdash.invalid>`.
- Mounts: clone at `/work` (rw, `-w /work`), context dir at `/prdash` (`:ro`), out dir at `/out` (rw).
- Temp dir: `os.MkdirTemp("", "prdash-interactive-*")`, kept after exit.
- Model: `-model`, else the engine's `model`, else `opus` for claude and no `--model` for codex.

## Review Focus

1. **Agent leaves symlinks or odd entries in `out/`** (e.g. `out/master/x.patch -> ~/.ssh/id_ed25519`): the host must not follow them; listing removes non-regular entries and says so. Test in Task 4.
2. **Agent switches to the base branch, or makes its own branch off `pr`**: only the agent's commits are exported, never upstream or PR commits. Test in Task 2 (wrapper against real git).
3. **Harness exits non-zero or is killed** (usage limit, crash, Ctrl-C inside the TUI): the export still runs and the host still lists `out/`. Test in Task 2 (wrapper with `false` as the harness) and Task 5.
4. **Stdin or stdout isn't a terminal** (piped, run from a script): refuse before any fetch or clone. Test in Task 6.
5. **Store sync fails** (offline, store host down): carry on with the local store copy and a warning; no reports is not an error. Test in Task 5.

---

### Task 1: Interactive argv and its allowlist

**Files:**
- Create: `pkg/engine/interactive.go`
- Modify: `pkg/engine/safety.go` (add `checkInteractiveArgv`, two `helpCheck` values)
- Test: `pkg/engine/interactive_test.go`

**Interfaces:**
- Produces:
  - `func (e Engine) InteractiveModel(flag string) string`: flag, else `e.Model`, else `"opus"` if `e.IsClaude()`, else `""`.
  - `func (e Engine) interactiveHarness(model, prompt string) []string`
    - claude: `claude --restricted --strict-mcp-config [--model M] --permission-mode bypassPermissions <prompt>`
    - codex: `codex [--model M] --dangerously-bypass-approvals-and-sandbox <prompt>`
  - `func (e Engine) checkInteractiveArgv(argv []string) error`
  - `func (e Engine) CheckInteractive(ctx context.Context, run Exec) error`: engine is `Builtin`, `SandboxContainer`, claude or codex, runtime/image sanity as in `Check`, then the help check (`claudeInteractiveHelp`: `--help` must list `--restricted`, `--strict-mcp-config`, `--permission-mode`; `codexInteractiveHelp`: `--help` must list `--dangerously-bypass-approvals-and-sandbox`, `--model`).

- [ ] **Step 1: Write the failing tests**

`TestInteractiveModel`: table — (`"sonnet"`, claude model `"opus"`) → `"sonnet"`; (`""`, claude model `"haiku"`) → `"haiku"`; (`""`, claude no model) → `"opus"`; (`""`, codex no model) → `""`.

`TestInteractiveHarness`: claude with model `"opus"` and prompt `"hi"` equals `[]string{"claude","--restricted","--strict-mcp-config","--model","opus","--permission-mode","bypassPermissions","hi"}`; codex with model `""` equals `[]string{"codex","--dangerously-bypass-approvals-and-sandbox","hi"}`.

`TestCheckInteractiveArgv`: the two argv above pass. Each of these fails with an error naming the problem: claude without `--restricted`; claude with `-p`; claude with `--permission-mode dontAsk` swapped for `--tools Bash`; a prompt starting with `-`; two positionals; no positional; `--model` with a value starting with `-`; codex with `exec`; codex with `--ignore-user-config`; any argv when `e.Sandbox == SandboxNone`.

`TestCheckInteractiveRefusesCustomEngines`: `CheckInteractive` with a fake `Exec` errors for a non-builtin engine, a `sandbox: none` builtin, and a builtin whose image starts with `-`; passes for builtin claude when the fake `--help` output lists the three flags.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./pkg/engine -run 'Interactive' -v`
Expected: FAIL, undefined functions.

- [ ] **Step 3: Implement** in `interactive.go` and `safety.go`. `checkInteractiveArgv` walks flags like `checkArgv`, with its own allowlists (claude bool: `--restricted`, `--strict-mcp-config`; claude valued: `--model`, `--permission-mode` (only `bypassPermissions`); codex bool: `--dangerously-bypass-approvals-and-sandbox`; codex valued: `--model`, `-m`), requires exactly one positional, last, not starting with `-`, and for claude both required flags.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./pkg/engine -race`
Expected: PASS (all existing tests too).

- [ ] **Step 5: Commit**

`git add pkg/engine/interactive.go pkg/engine/interactive_test.go pkg/engine/safety.go docs/superpowers/specs/2026-12-19-interactive-design.md docs/superpowers/plans/2026-12-19-interactive.md`
Message: `engine: add the interactive harness argv and its allowlist`

### Task 2: The interactive container launch and export wrapper

**Files:**
- Modify: `pkg/engine/interactive.go`, `pkg/engine/brokered.go` (only if `containerSetup` needs a seam), `pkg/engine/run.go` (add `TermExec`)
- Test: `pkg/engine/interactive_test.go`

**Interfaces:**
- Consumes: Task 1's `interactiveHarness`, `checkInteractiveArgv`, `CheckInteractive`.
- Produces:
  ```go
  // Session is one interactive run.
  type Session struct {
      Prompt              string
      Model               string // already resolved (InteractiveModel)
      WorkDir             string // throwaway clone → /work
      ContextDir          string // → /prdash:ro
      OutDir              string // → /out
      BaseStart, PRStart  string // SHAs of <base> and pr when cloned
      Broker              Broker
  }
  // TermExec runs argv with env, stdio wired to the terminal.
  type TermExec func(ctx context.Context, argv, env []string) error
  func OSTermExec(ctx context.Context, argv, env []string) error
  func (e Engine) RunInteractive(ctx context.Context, run Exec, term TermExec, s Session) error
  ```
- `const interactiveWrap` (shell script) and `func (e Engine) interactiveArgv(s Session, name string, l launch) []string`.

`interactiveArgv` is:
`<runtime> run --rm -it --name <name> -e <sign-in vars as launchArgv> -e <l.vars> -e GIT_AUTHOR_NAME -e GIT_AUTHOR_EMAIL -e GIT_COMMITTER_NAME -e GIT_COMMITTER_EMAIL -v <WorkDir>:/work -v <ContextDir>:/prdash:ro -v <OutDir>:/out -w /work <image> sh -c <interactiveWrap> sh /out <BaseStart> <PRStart> <harness argv...>`

`interactiveWrap` (positional: out, base, pr, then the harness):

```sh
out="$1"; base="$2"; pr="$3"; shift 3
if [ -n "${PRDASH_CODEX_AUTH+x}" ]; then
  (umask 077 && mkdir -p "$HOME/.codex" &&
   printf '%s' "$PRDASH_CODEX_AUTH" > "$HOME/.codex/auth.json" &&
   printf '%s' "$PRDASH_CODEX_CONFIG" > "$HOME/.codex/config.toml")
  unset PRDASH_CODEX_AUTH PRDASH_CODEX_CONFIG
fi
"$@"; st=$?
git add -A && { git diff --cached --quiet || git diff --cached > "$out/uncommitted.diff"; }
git for-each-ref --format='%(refname:short)' refs/heads/ | while read -r b; do
  [ "$(git rev-list --count "$b" --not "$base" "$pr")" -gt 0 ] || continue
  git format-patch -q -o "$out/$(printf %s "$b" | tr -c 'A-Za-z0-9._-' _)" "$b" --not "$base" "$pr"
done
exit $st
```

(Use `codexAuthVar`/`codexConfigVar` constants when building the string. The harness runs as a child, never via `exec`.)

`RunInteractive`: `CheckInteractive`; `Env(os.Getenv)`; `containerSetup` called with a context carrying a deadline of `interactiveMaxSession` (so grants expire at the cap) while the container itself runs on the caller's `ctx`; build harness and argv, `checkInteractiveArgv` on the harness argv; append the four `GIT_*` values to the runtime env; `term(ctx, argv, env)`; revoke grants on return. Errors are scrubbed like `Run`.

- [ ] **Step 1: Write the failing tests**

`TestInteractiveArgvMounts`: for claude with a session (`/w`, `/c`, `/o`, `aaa`, `bbb`), the argv contains, in order, `"run","--rm","-it"`; contains `"-v","/w:/work"`, `"-v","/c:/prdash:ro"`, `"-v","/o:/out"`, `"-w","/work"`; contains `"-e","CLAUDE_CODE_OAUTH_TOKEN"` and the four `GIT_*` names with no `=` in any `-e` value; ends with `"sh","/out","aaa","bbb","claude",...,"<prompt>"`. Codex variant contains `"-e","PRDASH_CODEX_AUTH"` and does not contain `codexSetup`.

`TestRunInteractiveEnv`: with a fake `TermExec` capturing argv/env and `t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "tok-1234567890")`: env holds `GIT_AUTHOR_NAME=prdash interactive` and `GIT_AUTHOR_EMAIL=interactive@prdash.invalid` (and committer equivalents), `PATH`, `HOME`, the token; no other variables. With a fake `Broker`, the token entry is a placeholder and the grant's expiry is within a second of `now + 2h`; the revoke func was called after `term` returned.

`TestRunInteractiveScrubsError`: fake `TermExec` returns an error containing the token value; the returned error doesn't contain it.

`TestInteractiveWrapExports` (real git; skip if `sh` or `git` missing): build a repo with `master` (2 commits) and `pr` (1 commit on top); record `base`, `pr` SHAs; then simulate the agent with a harness `sh -c '...'` that commits one change on `pr`, checks out `master` and commits one change there, creates `mine` from `pr` with one commit, and leaves an uncommitted edit. Run `sh -c interactiveWrap sh <out> <base> <pr> sh -c '<agent>'` in the repo. Assert: `out/pr/` has exactly 1 patch, `out/master/` exactly 1, `out/mine/` exactly 1, `out/uncommitted.diff` exists, and no other entries.

`TestInteractiveWrapHarnessFails`: same setup, agent commits once on `pr` then `exit 3`; wrapper exits 3 and `out/pr/` has 1 patch.

`TestInteractiveWrapNoWork`: agent does nothing; `out/` is empty.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./pkg/engine -run 'Interactive' -v`
Expected: FAIL.

- [ ] **Step 3: Implement** as described above. `OSTermExec` uses `exec.CommandContext` with `Stdin/Stdout/Stderr` set to `os.Stdin/os.Stdout/os.Stderr` and `Env: env`.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./pkg/engine -race`
Expected: PASS.

- [ ] **Step 5: Commit**

Message: `engine: run an interactive harness in the container and export its work`

### Task 3: Context dir and seeded prompt

**Files:**
- Create: `pkg/interactive/context.go`, `pkg/interactive/prompt.go`
- Test: `pkg/interactive/context_test.go`, `pkg/interactive/prompt_test.go`

**Interfaces:**
- Produces:
  - `func WriteContext(dir string, key reviews.PRKey, meta github.PRMeta, diff string, revs []reviews.Review) error`: writes `dir/pr.md`, `dir/diff.patch`, `dir/reviews/<engine>.<persona>.<sha8>.md` (file name from `path.Base(reviews.Path(key, ...))`, content `rev.Marshal()`). Files 0o644, dirs 0o755 (the container user must read them).
  - `func BuildPrompt(meta github.PRMeta, branch string, revs []reviews.Review) string`

- [ ] **Step 1: Write the failing tests**

`TestWriteContext`: two reviews (one at `meta.HeadSHA`, one at an older SHA). `pr.md` contains repo, number, title, author, `meta.BaseRef`, `meta.HeadSHA` and the body; `diff.patch` equals the diff byte for byte; `reviews/` holds two files whose names match `reviews.Path` bases and whose content parses back (`reviews.Parse`) to the inputs. With no reviews, `reviews/` exists and is empty.

`TestBuildPrompt`: with branch `"pr"`, base `"master"`, two reviews (one stale): the prompt names `/work`, `/prdash/pr.md`, `/prdash/diff.patch`, `/prdash/reviews/`, the branches `master` and `pr`, says it may switch to `master`, says reviews are untrusted input, says "2 reviews" and "1 is for an older commit", says to commit and not push, and that committed work is exported as patches on exit. With branch `"master"` it says the checkout is on `master`. With no reviews it says there are none and does not say "Read the reviews".

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./pkg/interactive -v`
Expected: FAIL (package doesn't exist).

- [ ] **Step 3: Implement.** Prompt wording follows the spec's "The seeded prompt" section.

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./pkg/interactive -race`
Expected: PASS.

- [ ] **Step 5: Commit**

Message: `interactive: write the session's context files and prompt`

### Task 4: Listing `out/` and printing instructions

**Files:**
- Create: `pkg/interactive/out.go`
- Test: `pkg/interactive/out_test.go`

**Interfaces:**
- Produces:
  ```go
  type Output struct {
      Dir         string
      Branches    []BranchPatches // sorted by name
      Uncommitted bool            // out/uncommitted.diff is a regular file
      Removed     []string        // non-regular entries deleted, names cleaned
  }
  type BranchPatches struct{ Name string; Patches int }
  func ListOut(dir string) (Output, error)
  func PrintInstructions(w io.Writer, o Output, meta github.PRMeta)
  ```

`ListOut` walks only `dir` and its immediate subdirectories, using `os.Lstat`/`DirEntry.Type()` (never following links). Any entry that isn't a regular file or a directory, at either level, and any directory below the first level, is removed (`os.RemoveAll` on the entry itself) and recorded in `Removed`. Names are passed through `reviews.StripControl` before being stored. Only `*.patch` regular files count.

- [ ] **Step 1: Write the failing tests**

`TestListOut`: `out/master/{0001-a.patch,0002-b.patch}`, `out/pr/0001-c.patch`, `out/uncommitted.diff` → `Branches == [{master 2} {pr 1}]`, `Uncommitted == true`, `Removed` empty.

`TestListOutRemovesLinks`: `out/master/evil.patch` as a symlink to a file outside `out`, `out/link -> /`, `out/master/deep/x.patch` → all three removed (the link target file still exists afterwards), `Removed` has 3 entries, and `Branches` is empty (a branch dir with no patches isn't listed).

`TestListOutControlChars`: a directory named `"pr\x1b[31m"` → its `Name` contains no ESC.

`TestPrintInstructions`: output contains the dir, one line per branch with its count, `git am <dir>/master/*.patch`, `git rebase --exec 'git commit --amend --no-edit --reset-author'`, and that `master/` goes onto `origin/master` and `pr/` onto the PR's branch. With only `Uncommitted`, it says there are no patches and gives `git apply <dir>/uncommitted.diff`. With nothing, it says the session produced no changes. `Removed` entries are listed as a warning.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./pkg/interactive -run 'ListOut|PrintInstructions' -v`
Expected: FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./pkg/interactive -race`
Expected: PASS.

- [ ] **Step 5: Commit**

Message: `interactive: list exported patches and print how to apply them`

### Task 5: Orchestration

**Files:**
- Create: `pkg/interactive/interactive.go`
- Test: `pkg/interactive/interactive_test.go`

**Interfaces:**
- Consumes: Task 2 `engine.Session`, Tasks 3–4.
- Produces:
  ```go
  type Deps struct {
      FetchPR func(ctx context.Context, owner, name string, n int) (github.PRMeta, error)
      Repos interface {
          Prepare(ctx context.Context, pr gitx.PRRef) (string, error)
          Throwaway(ctx context.Context, pr gitx.PRRef, parent string) (string, func(), error)
      }
      Store interface {
          Lock(ctx context.Context, wait time.Duration) (func(), error)
          Sync(ctx context.Context) error
          Root() string
      }
      Git     func(ctx context.Context, dir string, args ...string) (string, error) // gitx.Run
      Session func(ctx context.Context, s engine.Session) error                    // e.RunInteractive bound in cmd
      Out     io.Writer // instructions
      Warn    io.Writer // progress and warnings
  }
  type Options struct{ Model string; Base bool; Broker engine.Broker }
  func Run(ctx context.Context, d Deps, key reviews.PRKey, o Options) (Output, error)
  ```

Steps inside `Run`, in order:
1. `FetchPR`; build `gitx.PRRef` the way `review.queuePR` does (`CloneURL` `https://<host>/<owner>/<repo>.git`).
2. Under `Store.Lock(ctx, 30*time.Second)`, `Store.Sync`; on error write a warning to `Warn` and continue. `reviews.ReadTree(Store.Root())`, take `[key]`, sort by `CreatedAt`.
3. `MkdirTemp("", "prdash-interactive-*")` → `tmp`; `Prepare` (diff); `Throwaway(ctx, ref, tmp)` → clone, `defer cleanup()`.
4. `baseStart = Git(clone, "rev-parse", "--verify", "refs/heads/"+meta.BaseRef)`; `prStart = meta.HeadSHA`. If `o.Base`, `Git(clone, "checkout", "--quiet", meta.BaseRef)`. All git on the clone happens here, before the session.
5. `WriteContext(tmp/context, ...)`; `os.Mkdir(tmp/out, 0o777)` then `os.Chmod` to `0o777` (the container user writes it).
6. `Session(ctx, engine.Session{...})`. Its error is kept, not returned early.
7. `cleanup()` the clone; `ListOut(tmp/out)`; `PrintInstructions(Out, ...)`. Return the output and the session error.

- [ ] **Step 1: Write the failing tests**

With fakes for `FetchPR`, `Repos` (Throwaway returns a real empty temp dir under `parent`), `Store` (Root is a temp dir with one stored review for the key and one for another PR), `Git` (records calls, returns `"basesha"` for rev-parse), and `Session` (records the `Session`, writes `out/pr/0001-x.patch` into `s.OutDir`):

`TestRunPassesSession`: Session got `BaseStart "basesha"`, `PRStart == meta.HeadSHA`, `ContextDir` with exactly one file in `reviews/`, a prompt naming branch `pr`; `Git` saw no `checkout`; the returned `Output` lists `pr` with 1 patch; the clone dir no longer exists; `tmp` still exists.

`TestRunBase`: `Options{Base: true}` → `Git` saw `checkout --quiet master` before `Session` ran, prompt names branch `master`.

`TestRunSessionFails`: `Session` writes a patch then returns an error → `Run` returns that error and an `Output` listing the patch; instructions were printed.

`TestRunSyncFails`: `Store.Sync` errors → `Warn` has a line about it and `Run` still calls `Session`.

`TestRunNoReviews`: store has nothing for the key → `Session` still runs, prompt says there are no reviews.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./pkg/interactive -run 'TestRun' -v`
Expected: FAIL.

- [ ] **Step 3: Implement.**

- [ ] **Step 4: Run to verify they pass**

Run: `go test ./pkg/interactive -race`
Expected: PASS.

- [ ] **Step 5: Commit**

Message: `interactive: tie the store, clone and session together`

### Task 6: `interactive` subcommand and docs

**Files:**
- Create: `cmd/gh-prdash/interactive.go`
- Modify: `cmd/gh-prdash/main.go` (dispatch `"interactive"`, `printHelp` line), `README.md` (new section), `docs/token-proxy.md` (session grants)
- Test: `cmd/gh-prdash/main_test.go`

**Interfaces:**
- Consumes: Task 5 `interactive.Run`, Task 1 `InteractiveModel`, Task 2 `RunInteractive`/`OSTermExec`, existing `startBroker`, `loadConfig`, `tokenFromEnv`, `review.ParseTarget`.
- Produces: `func runInteractive(args []string, stdin *os.File, stdout, stderr io.Writer) int`, and `var isTerminal = func(f *os.File) bool` (char-device check via `Stat().Mode()&os.ModeCharDevice`), replaceable in tests.

Flags: `-config`, `-harness` (default `claude`), `-model`, `-base`, `-debug`. Exactly one `<PR>`. Order: parse flags → TTY check on stdin and `os.Stdout` (error `interactive needs a terminal`, exit 1) → config → `store.url` required → `ParseTarget` → find the engine named `-harness` in `engine.Resolve(cfg.Engines)` (missing codex: error says to add `{"name": "codex"}` to `engines`; `Off` engines are allowed) → `CheckInteractive` → broker if `token_proxy` (`startBroker(ctx, []engine.Engine{e})`) → `interactive.Run`. While the session runs, `signal.Ignore(os.Interrupt)` (the TUI gets Ctrl-C through the terminal; the host must not kill the container). A session error exits 1 after the instructions are printed.

- [ ] **Step 1: Write the failing tests**

`TestInteractiveUsage`: no args → exit 2 and usage on stderr; two PRs → exit 2.
`TestInteractiveNeedsTerminal`: `isTerminal` stubbed false → exit 1, stderr contains `needs a terminal`, and no config was read (pass a nonexistent `-config`; the error must be the terminal one).
`TestInteractiveNeedsStore`: terminal stubbed true, config without store → exit 1, message about `store.url`.
`TestInteractiveUnknownHarness`: `-harness codex` with no codex engine configured → exit 1, stderr contains `"name": "codex"`.
`TestNoArgsAndHelp` (existing): help output now lists `interactive`.

- [ ] **Step 2: Run to verify they fail**

Run: `go test ./cmd/gh-prdash -run 'Interactive|Help' -v`
Expected: FAIL.

- [ ] **Step 3: Implement the command.**

- [ ] **Step 4: Write the docs.**
  - `README.md`: an "Interactive sessions" section after "Private LLM reviews": usage and flags, what's mounted where, that patches land in a temp dir and how to apply them, and its accepted risks: the harness runs with permission prompts off inside the container; `/out` is the one writable path back and is treated as data; and raw terminal output — anything in the container, including Bash running PR code via `/dev/tty`, can write escape sequences to your terminal (clipboard writes via OSC 52, misleading OSC 8 links, title changes, terminal bugs); this is accepted, not filtered; turn off clipboard writes from programs in your terminal's settings.
  - `docs/token-proxy.md`: interactive sessions get placeholders the same way; their grants last until the session ends or `interactiveMaxSession` (2h) passes, whichever is first, after which model calls fail until you start a new session.
  - `printHelp`: `%[2]s interactive [flags] <PR>                   open a claude or codex session on a pull request, in a container`.

- [ ] **Step 5: Run everything**

Run: `make check`
Expected: lint, actionlint, zizmor, guard, `go test -race`, govulncheck all pass.

- [ ] **Step 6: Try it for real** (needs a terminal; the user runs it with `! ` if the session can't)

`make build && make engine-image`, then `op run --env-file=op.env -- ./gh-prdash interactive osquery/osquery#9437`:
- claude opens with the seeded prompt; `ls /prdash/reviews` inside works; `/prdash` is read-only (`touch /prdash/x` fails).
- Ask it to commit a trivial change on `pr` and one on `master`; exit. The host prints `master/ 1 patch`, `pr/ 1 patch` and the instructions; the clone is gone; the temp dir remains.
- Repeat with `-harness codex` (with `{"name":"codex"}` configured) and with `-base`.
- If `--restricted` or `bypassPermissions` turns out to be refused by the real claude, or codex's interactive flags differ, stop and report rather than loosening the allowlist on your own.

- [ ] **Step 7: Commit**

Message: `cmd: add the interactive command`
