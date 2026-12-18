# prdash

prdash is a local web dashboard of GitHub pull request review state. It reads the repos named in your config through the GitHub API (queries only, nothing is changed), and shows each PR's reviews, checks and merge readiness in lanes. It binds to a loopback address only, and the token comes from `GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`.

```bash
make build && ./prdash -config ~/.config/prdash/config.json
```

The design is in [docs/](docs/); start with the spec there. `make check` runs lint, workflow checks, the guard, tests and govulncheck.
