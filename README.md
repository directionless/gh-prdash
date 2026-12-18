# prdash

prdash is a local web dashboard of GitHub pull request review state. It reads the repos named in your config through the GitHub API (queries only, nothing is changed), and shows each PR's reviews, checks and merge readiness in lanes. It binds to a loopback address only, and the token comes from `GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`.

```bash
make build && ./prdash -config ~/.config/prdash/config.json
```

The design is in [docs/](docs/); start with the spec there. `make check` runs lint, workflow checks, the guard, tests and govulncheck.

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
