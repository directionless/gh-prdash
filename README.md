# prdash

prdash is a local web dashboard of GitHub pull request review state. It reads the repos named in your config through the GitHub API (queries only, nothing is changed), and shows each PR's reviews, checks and merge readiness in lanes. It binds to a loopback address only, and the token comes from `GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`.

```bash
make build && ./prdash -config ~/.config/prdash/config.json
```

The design is in [docs/](docs/); start with the spec there. `make check` runs lint, workflow checks, the guard, tests and govulncheck.

## Config

The config is JSON, read from `-config FILE`, else `$XDG_CONFIG_HOME/prdash/config.json`, else `~/.config/prdash/config.json`. `config.example.json` is a starting point, and `prdash -check-config` validates a file. Unknown fields are rejected.

- `repos` (required): the repositories to watch. Each entry has `repo` as `owner/name` (listed once, case-insensitively) and an optional `cla_check`. `cla_check` is a Go regular expression matched against check run and commit status names. Matching checks feed the CLA column, and a failing one keeps a PR out of the Ready lane. They are left out of the CI roll-up. For osquery it is `^EasyCLA$`. Leave it out for a repo with no CLA.
- `copilot_login`: the login of the Copilot reviewer, whose reviews get their own column. Default `copilot-pull-request-reviewer`.
- `ignore_logins`: reviewers to leave out of the "others" list, for example bots that review as users.
- `listen`: the address to serve on. It must be loopback (`127.0.0.1`, `::1` or `localhost`). Default `127.0.0.1:8765`.
- `refresh_minutes`: how often to refetch from GitHub, at least 1. Default 5.

## Trying it for real

Automated tests use fakes, so check against live GitHub once:

1. `mkdir -p ~/.config/prdash && cp config.example.json ~/.config/prdash/config.json` (repos: `osquery/osquery`), then `gh auth login` or export `GH_TOKEN`.
2. `make build && ./prdash`. Without a token it still serves, and the page banner says what to do.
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
- It is a standalone command, not a `gh` extension yet.
