# gh-prdash

> [!NOTE]
> This project, code and documentation alike, was generated with an LLM.
> Caveat emptor: check it yourself before you rely on it.

prdash is a local web dashboard of GitHub pull request review state. It reads the repos named in your config through the GitHub API (queries only, nothing is changed), and shows each PR's reviews, checks and merge readiness in lanes. It binds to a loopback address only, and the token comes from `GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`.

It runs the same either way:

```bash
gh extension install directionless/gh-prdash   # then: gh prdash serve
# or build and run it directly:
make build && ./gh-prdash serve
```

To review pull requests with LLM engines instead: `gh-prdash review <PR>...`.

Inside gh or not, it finds the token the same way. To keep the token in 1Password, copy `op.env.example` to `op.env` (gitignored), point it at your item, and run `op run --env-file=op.env -- ./gh-prdash serve` (or `-- gh prdash serve`).

The design is in [docs/](docs/); start with the spec there. `make check` runs lint, workflow checks, the guard, tests and govulncheck.

## Config

The config is JSON, read from `-config FILE`, else `$XDG_CONFIG_HOME/prdash/config.json`, else `~/.config/prdash/config.json`. `config.example.json` is a starting point, and `gh-prdash -check-config` validates a file. Unknown fields are rejected.

- `repos` (required): the repositories to watch. Each entry has `repo` as `owner/name` (listed once, case-insensitively) and an optional `cla_check`. `cla_check` is a Go regular expression matched against check run and commit status names. Matching checks feed the CLA column, and a failing one keeps a PR out of the Ready lane. They are left out of the CI roll-up. For osquery it is `^EasyCLA$`. Leave it out for a repo with no CLA.
- `copilot_login`: the login of the Copilot reviewer, whose reviews get their own column. Default `copilot-pull-request-reviewer`.
- `ignore_logins`: reviewers to leave out of the "others" list, for example bots that review as users.
- `listen`: the address to serve on. It must be loopback (`127.0.0.1`, `::1` or `localhost`). Default `127.0.0.1:8765`.
- `refresh_minutes`: how often to refetch from GitHub, at least 1. Default 5.
- `store`: `{"url": ...}`, the git remote the reviews are committed to. Required for `review`.
- `personas_dir`: the folder of persona files. A relative path is relative to the config file. Default `personas/` next to the config file.
- `token_proxy`: give engine containers placeholders instead of sign-in tokens (see below; default true).
- `engines`: engine definitions (`name`, `model`, `command`, `diff_args`, `repo_args`, `sandbox` as `container` or `none`, `runtime`, `image`, and `jobs`: how many reviews it runs at once, default 1; `0` turns the engine off unless you pick it with `-engine`). The built-in `claude` engine is used unless you name it here to override its model or more. `{"name": "codex"}` adds the built-in codex engine (see below). Engine and persona names (persona names come from the persona file names) use lowercase letters, digits, `_` and `-`.
- `review_timeout_minutes`: how long one engine run may take. Default 10.

## Private LLM reviews

`gh-prdash review <PR>` has LLM engines review a pull request, one review per persona (security, slop, conventions...), and commits each to a private git repo (the store). The dashboard's "my LLMs" column shows them. Nothing is posted to GitHub.

Setup:

1. Copy the personas next to your config file and edit them: `cp -r personas.example ~/.config/prdash/personas`. Each file is a persona. Its frontmatter sets `context` (`diff` or `repo`) and optionally `engines`, a comma-separated list of the engines that may run it, most preferred first (default: any, picked at random for each review). `personas_dir` in the config names another folder; a relative path is relative to the config file, and the default is `personas` next to it.
2. Create an empty private repo on Forgejo (or any git host you can push to) and add it to the config as the store. `personas_dir` and `engines` are optional; this sets the built-in claude engine's model:

   ```json
   "store": {"url": "ssh://git@forgejo.example/you/prdash-reviews.git"},
   "engines": [{"name": "claude", "model": "opus"}]
   ```

3. Start Apple `container` once with `container system start`, then `make engine-image` builds `prdash-engine:latest` (override with `CONTAINER=` and `ENGINE_IMAGE=`).
4. Run `claude setup-token`, store the token in 1Password, and add it to `op.env` as `CLAUDE_CODE_OAUTH_TOKEN` (see `op.env.example`).
5. `make build`, then `op run --env-file=op.env -- ./gh-prdash review <PR>`. Flags: `-persona` and `-engine` (repeatable) narrow the run, `-force` reruns a review that already exists. Name several PRs to review them in one run.

   Each PR and persona pair is one review, run by one engine: whichever engine the persona allows has a free slot, preferring the ones it lists first; a persona with no list prefers a random engine for each review. Engines run up to their `jobs` at once, so `"jobs": 2` on claude runs two containers in parallel. A review already done at the PR's head by any engine the persona allows is skipped. PRs are fetched one at a time and each is pushed to the store when its last review finishes. A failed review or PR doesn't stop the rest.

   If an engine reports a usage limit or quota (claude's "usage limit reached" or "hit your limit"), it gets no more reviews this run, and nothing is saved for that review. The review goes back in the queue for another engine; reviews no engine can take are reported as not run, and once every engine is limited no more PRs are fetched. Run the same command again once the limit resets; reviews that already exist are skipped.

Verify the image with `container run --rm prdash-engine:latest claude --version` (and `codex --version`).

To spread reviews across your ChatGPT subscription too, add `{"name": "codex", "jobs": 2}` to `engines` and sign codex in on your machine with `codex login`. prdash reads codex's sign-in from `~/.codex/auth.json` (or `$CODEX_HOME`), so codex must keep it in a file, not the keychain (`cli_auth_credentials_store = "file"` in `~/.codex/config.toml`). Before each codex review it checks the access token: with less than two days left, it runs `codex exec "reply ok"` on your machine, which makes codex refresh it. The container gets a copy of that file through one variable, `PRDASH_CODEX_AUTH`, with the refresh token replaced by a placeholder and any API key removed, so it can use the access token (good for up to 10 days) but never get a new one. Inside the container codex's own sandbox is off, as the container is the sandbox, and it gets a `config.toml` (through `PRDASH_CODEX_CONFIG`) that turns off analytics, ChatGPT apps and plugins; see [docs/token-proxy.md](docs/token-proxy.md). With `"sandbox": "none"` it runs on your machine with `--sandbox read-only` and `--ignore-user-config`.

The accepted risk, with `"token_proxy": false`: the engine container holds `CLAUDE_CODE_OAUTH_TOKEN` (or, for codex, an access token and id token), and the model inside it can run Bash on the PR's code, which is untrusted. A malicious PR could try to make it leak the token. Only that one variable enters the container, and the only mount is a throwaway clone at `/work`, so no other secrets, ssh agent or home directory are reachable. The token is long-lived and tied to your subscription, so a leak could be used for anything that subscription can do until you revoke it. A leaked codex access token works until it expires, at most 10 days, and can't be renewed without the refresh token, which never enters the container. Review PRs from sources you are willing to take that risk on.

The token proxy, on by default, removes most of that risk. prdash runs a proxy on the container network's gateway address (Apple `container` only, found with `container network inspect default`), and each container gets a random placeholder instead of the real token: claude through `CLAUDE_CODE_OAUTH_TOKEN` with `ANTHROPIC_BASE_URL` pointed at the proxy, codex through an `auth.json` whose tokens keep their claims but have a fake signature, with codex's model calls pointed at the proxy (an interactive codex session reaches it over HTTPS, see the doc). The proxy swaps the placeholder for the real token and forwards to `api.anthropic.com` or `chatgpt.com/backend-api`, and refuses anything else: an unknown placeholder, one sent to the other service, or one from a run that has ended. A leaked placeholder is useless outside prdash and stops working when its review finishes or its `review_timeout_minutes` runs out. After each review prdash logs how many requests went through the proxy; `review -debug` logs each one. Design, invariants and how to check it: [docs/token-proxy.md](docs/token-proxy.md). It also sets `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` in claude containers, since telemetry and update checks bypass the proxy.

An engine with `"sandbox": "none"` runs its command directly on your machine instead of in a container. prdash then refuses Bash: the built-in claude engine runs with no tools on the diff, or Read, Grep and Glob on a repo clone. That limits what a hostile PR can do, but it is no isolation: the process has your user's file access and network, and it inherits prdash's whole environment, which under `op run` includes `GH_TOKEN` and `CLAUDE_CODE_OAUTH_TOKEN`. A custom `command` is only as safe as you make it.

## Interactive sessions

`gh-prdash interactive <PR>` opens a claude (or codex) session on a pull request, in a container, on a throwaway clone. You work with the harness at your terminal; when you exit, the commits you made are exported as patches and prdash prints how to apply them. Nothing is pushed or posted.

```
op run --no-masking --env-file=op.env -- ./gh-prdash interactive [flags] <PR>
```

`--no-masking` matters: by default `op run` pipes output through itself to hide secrets, so prdash doesn't get a terminal. prdash never prints a token, and with the token proxy (the default) the container only has placeholders.

Flags: `-harness claude|codex` (default `claude`; codex needs `{"name": "codex"}` in `engines`), `-model` (default: the engine's `model`, else `opus` for claude, and codex's own default), `-base` (start on the PR's base branch instead of its head), `-config`, `-debug`. It needs a terminal on stdin and stdout, `store.url` in the config (earlier reviews of the PR are given to the session), and the same container setup as reviews. Only the built-in engines with `"sandbox": "container"` can run it.

What the container sees:

- `/work` (read-write, the working directory): a throwaway clone with two branches, `pr` (the PR's head, checked out unless `-base`) and the base branch.
- `/prdash` (read-only): the PR's metadata, diff and stored reviews (`/prdash/reviews`).
- `/out` (read-write): where the exported patches land.
- Environment: the sign-in (or its placeholder), a fixed git identity (`prdash interactive`), and your `TERM` if it's a plain terminal name. Nothing else.

The tokens are placeholders when `token_proxy` is on (see [docs/token-proxy.md](docs/token-proxy.md)); a session's grants last until it ends or 2 hours pass, after which model calls fail and you start a new session. The clone is deleted when the session ends. The patches stay in a temp directory, `prdash-interactive-*` under your temp dir, which prdash keeps and names when you exit, with one subdirectory per branch (`pr/`, `<base>/`). Apply them with `git am`, from a checkout of the PR (`gh pr checkout <N>`) for `pr/`; the printed instructions give the exact commands.

Only commits on branches are exported, not a detached HEAD: have the harness commit on `pr` or the base branch. Uncommitted work, binary files included, is saved as `uncommitted.diff`.

Accepted risks:

- The harness can run Bash on the PR's code, which is untrusted. codex runs with its approvals off; claude keeps `--restricted` and runs in auto mode: its classifier approves routine edits and commands, and it asks you about the rest. The container's reach is the same as for reviews: a placeholder instead of a token, the clone, and nothing else of yours.
- Never sign in inside the session (claude's `/login`, codex's sign-in screen). If it asks you to, for example after the 2-hour grant ends or when the placeholder is refused, exit and start a new session. Signing in would put a real token, refresh token included, in a container running the PR's untrusted code, where the token proxy can't protect it and it outlives the session. prdash can't stop you doing this.
- `/out` is the one writable path back to your machine. prdash treats it as data: it only lists it, never runs or parses what is in it, and removes links and other odd entries. Read a patch before you `git am` it.
- Raw terminal output: the session's output goes straight to your terminal, and anything in the container, including Bash running PR code through `/dev/tty`, can write escape sequences to it: clipboard writes (OSC 52), misleading links (OSC 8), title changes, or exploits of terminal bugs. This is accepted, not filtered. Turn off clipboard writes from programs in your terminal's settings.

## Trying it for real

Automated tests use fakes, so check against live GitHub once:

1. `mkdir -p ~/.config/prdash && cp config.example.json ~/.config/prdash/config.json` (repos: `osquery/osquery`), then `gh auth login`, export `GH_TOKEN`, or set up `op.env`.
2. `make build && ./gh-prdash serve` (or `op run --env-file=op.env -- ./gh-prdash serve`). Without a token it still serves, and the page banner says what to do.
3. The page loads within a few seconds, and the PR count matches `gh pr list -R osquery/osquery --limit 500 | wc -l`.
4. Your own reviewed PRs land in the expected lanes (spot-check 3 against GitHub).
5. The CLA column shows the `EasyCLA` status.
6. Sorting, the swimlane toggle, drafts, collapse and the refresh button all work, and the toggles survive a reload.
7. The `+A -D` link lands on the PR's diff.
8. `curl -H 'Host: evil.example:8765' http://127.0.0.1:8765/` returns 421, and Ctrl-C exits cleanly.

Note anything surprising here under "Known gaps".

## Known gaps

- Not yet tested against live GitHub: the fixtures are hand-written to match the GraphQL query. The checklist above is how to find out.
- Each PR's commits, reviews and checks are read 100 at a time without paging, so a PR with more than 100 of any of them is only partly shown.
- `gh extension install` needs a published release (`make release-patch`); until then, run the binary directly. Release assets are named `gh-prdash_<version>_<os>-<arch>`, which is what gh looks for.
- A fine-grained token without Actions read access may fail a repo's fetch (the query reads each check's workflow name). Classic and `gh` tokens are fine.
- If every repo fails on the first fetch (e.g. no token), the page stays on "loading…" with the error banner instead of showing it as loaded.
