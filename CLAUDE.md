# gh-prdash

A PR dashboard (`serve`) and private LLM reviews (`review`). The README
covers using it; `docs/superpowers/specs/` has the original designs.

## Working here

- `make check` before committing: lint, actionlint, zizmor, guard,
  `go test -race`, govulncheck. Git hooks live in `.githooks`.
- Standard library only. The depguard allowlist in `.golangci.yml` is the
  list of approved modules; ask before adding one.
- Commits: `area: summary`, a blank line, then the body.

## Security-sensitive code: read before changing

LLM reviews run a model with Bash on untrusted PR code, inside a container.
The code that decides what the container can reach:

- `pkg/engine/safety.go`: the argv allowlists for claude and codex. A flag
  that isn't listed is refused.
- `pkg/engine/engine.go` (`Argv`, `Env`): only named variables and a
  throwaway clone go into the container.
- `pkg/engine/codex.go`: the container's copy of the codex sign-in, which
  never includes the refresh token.
- `pkg/broker` and `pkg/engine/brokered.go`: the token proxy, which gives
  containers placeholders instead of tokens. **Read `docs/token-proxy.md`
  first**: it lists the invariants and how to check it works.
- `scrub` in `pkg/engine/run.go`: token values are removed from engine
  output and errors.

Never print or log a token's value, in code or while debugging. Inspect
key names and JWT expiry only.
