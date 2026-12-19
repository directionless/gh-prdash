# gh-prdash

prdash is a local web dashboard of GitHub pull request review state. It reads the repos named in your config through the GitHub API (queries only, nothing is changed), and shows each PR's reviews, checks and merge readiness in lanes. It binds to a loopback address only, and the token comes from `GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`.

It runs the same either way:

```bash
gh extension install directionless/gh-prdash   # then: gh prdash serve
# or build and run it directly:
make build && ./gh-prdash serve
```

To review a pull request with LLM engines instead: `gh-prdash review <PR>`.

Inside gh or not, it finds the token the same way. To keep the token in 1Password, copy `op.env.example` to `op.env` (gitignored), point it at your item, and run `op run --env-file=op.env -- ./gh-prdash serve` (or `-- gh prdash serve`).

The design is in [docs/](docs/); start with the spec there. `make check` runs lint, workflow checks, the guard, tests and govulncheck.

## Config

The config is JSON, read from `-config FILE`, else `$XDG_CONFIG_HOME/prdash/config.json`, else `~/.config/prdash/config.json`. `config.example.json` is a starting point, and `gh-prdash -check-config` validates a file. Unknown fields are rejected.

- `repos` (required): the repositories to watch. Each entry has `repo` as `owner/name` (listed once, case-insensitively) and an optional `cla_check`. `cla_check` is a Go regular expression matched against check run and commit status names. Matching checks feed the CLA column, and a failing one keeps a PR out of the Ready lane. They are left out of the CI roll-up. For osquery it is `^EasyCLA$`. Leave it out for a repo with no CLA.
- `copilot_login`: the login of the Copilot reviewer, whose reviews get their own column. Default `copilot-pull-request-reviewer`.
- `ignore_logins`: reviewers to leave out of the "others" list, for example bots that review as users.
- `listen`: the address to serve on. It must be loopback (`127.0.0.1`, `::1` or `localhost`). Default `127.0.0.1:8765`.
- `refresh_minutes`: how often to refetch from GitHub, at least 1. Default 5.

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
