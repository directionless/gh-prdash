# Token proxy

Engine containers run an LLM CLI (Claude Code, codex) against untrusted PR
code, with Bash. A malicious PR can try to make the model leak whatever
credentials the container holds. The token proxy makes sure the container
holds nothing worth leaking: it gets a placeholder, and prdash's proxy
swaps the placeholder for the real sign-in token on the way out.

It is on by default; `"token_proxy": false` in the config turns it off and
passes the tokens into containers instead.

## Threat model

- **In scope:** a model in an engine container, steered by a PR, reads its
  environment and files and sends what it finds anywhere on the internet.
  Network egress stays open on purpose: reviewers sometimes need to read
  external specs.
- **What the proxy guarantees:** the real tokens never enter a container.
  A placeholder only works through the proxy, only for the service it was
  granted for, and only until its review ends (revoked when the run
  returns, and expiring at the run's deadline regardless).
- **Not covered:** while a review runs, the container can spend the
  subscription's quota through the proxy, and it can send the diff or clone
  anywhere. Without the proxy (`token_proxy` off), the container holds the
  claude setup-token (long-lived) and codex's access token (up to 10 days);
  see the README's "accepted risk".

## How it works

```
container                         prdash (host)                       upstream
---------                         -------------                       --------
CLAUDE_CODE_OAUTH_TOKEN=<ph>      broker on <gateway>:<port>
ANTHROPIC_BASE_URL=http://<gw>:<port>/anthropic
   Authorization: Bearer <ph> --> /anthropic/v1/messages
                                  <ph> granted for anthropic, live?
                                  swap in real token -------------->  https://api.anthropic.com/v1/messages
```

- **Broker** (`pkg/broker`): a reverse proxy on `httputil.ReverseProxy`.
  `/<upstream>/<path>` goes to that upstream's base URL plus `<path>`.
  Upstreams are fixed in `engine.BrokerUpstreams`:
  `anthropic` → `https://api.anthropic.com`,
  `backend-api` → `https://chatgpt.com/backend-api` (codex's paths depend on its base URL containing `/backend-api`, so the name matters).
  The broker looks for a placeholder in `Authorization` (with or without a
  scheme) and `X-Api-Key`, and refuses the request (403) unless every auth
  header carries a placeholder that is granted, unexpired and granted for
  that upstream. No auth header is also a 403. Responses stream
  (`FlushInterval: -1`); WebSocket upgrades pass through.
- **Grants:** `Grant(upstream, placeholder, token, expires)` returns a
  revoke func. `engine.Run` grants per run and defers the revoke; `expires`
  is the run's context deadline (`review_timeout_minutes`), so a
  placeholder outlives its review by nothing, even if revoke never runs.
  Revoke logs `token proxy grant ended … requests=N refused=M`, or a
  warning if the grant was never used.
- **Listening address:** the container network's gateway, found with
  `container network inspect default` (`status.ipv4Gateway`, e.g.
  `192.168.64.1`), port chosen by the OS. Only Apple `container` is
  supported (`engine.BrokerHost`). Not loopback: containers are VMs and
  can't reach the host's loopback. Not `0.0.0.0`: no need to face the LAN.
- **Lifecycle:** `cmd/gh-prdash/review.go` starts the broker before
  `review.Run` when `cfg.TokenProxy` is set (the default) and at least one
  engine runs in a container, and closes it after. It reaches
  engines through `review.Deps.Broker` → `engine.Request.Broker`.

### Interactive sessions

`gh-prdash interactive` starts the broker the same way and gives its
container placeholders exactly as a review does (same grants, same
upstreams). Its grants last until the session ends or
`interactiveMaxSession` (2 hours, `pkg/engine/interactive.go`) passes,
whichever comes first. After that the proxy refuses the placeholder, model
calls fail, and you start a new session. The container may keep running
until you exit, but it can no longer reach the model.

For codex the broker serves HTTPS. Codex's TUI checks the ChatGPT
workspace at start (`account/read`, "workspace routing") and refuses a
ChatGPT backend that isn't `https` ("workspace backend must use an HTTPS
origin without credentials"); `codex exec` doesn't run that check, so
reviews stay on plain HTTP. `broker.StartTLS` makes a CA for that one
broker, signs a certificate for the gateway's IP address with it, and
drops the CA's private key (the CA also carries an IP name constraint for
that address, as defence in depth). The CA certificate
(public) goes into the container as `PRDASH_CA_CERT`; the wrapper appends
it to the image's system roots and points `CODEX_CA_CERTIFICATE` at the
bundle. The container can't mint certificates with it: it has no key, and
the key is discarded and never written anywhere. Interactive codex also uses codex's
built-in provider (`openai_base_url = "<broker>/backend-api/codex"`)
rather than `[model_providers.prdash]`, and trusts `/work`
(`codexInteractiveConfig`). Interactive codex refuses to start behind a
plain-HTTP broker.

Accepted risk: nothing stops the user signing in from inside the session
(claude's `/login`, codex's sign-in screen), which claude or codex may
offer once the placeholder is refused. Doing so would put a real token,
refresh token included, in a container running untrusted PR code, beyond
the proxy's reach and outliving the session's grant. The README tells
users never to sign in there and to exit and start a new session instead.

### What each engine gets (`engine.containerSetup`, `pkg/engine/brokered.go`)

- **claude:** `CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-prdash-<32 hex>` (the
  prefix keeps a setup-token's shape in case Claude Code checks it),
  `ANTHROPIC_BASE_URL=<broker>/anthropic`, and
  `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, because telemetry and update
  checks go straight to their own hosts, not the base URL.
- **codex:** the container auth.json (see the README: refresh token
  replaced, API key dropped) with the access token's and id token's
  signatures replaced by `prdash<32 hex>`. Codex can still read their
  claims (expiry, account, plan); OpenAI won't accept them. The whole fake
  access token is the placeholder. Codex is pointed at the broker by the
  container's `config.toml` (`codexConfig`, passed in `PRDASH_CODEX_CONFIG`
  and written by `codexSetup` next to auth.json):
  - `model_provider = "prdash"`, a `[model_providers.prdash]` with
    `base_url = "<broker>/backend-api/codex"`, `wire_api = "responses"`,
    `requires_openai_auth = true`
  - `chatgpt_base_url = "<broker>/backend-api/"`

  This follows OpenAI's "sign in with ChatGPT through a gateway" and
  Tailscale Aperture's codex-subscription setup.

### Codex's config file

Every codex container gets a `config.toml`, with or without the proxy. It
turns off what a review doesn't need, which would only send requests
elsewhere. Because of that file, the container runs codex without
`--ignore-user-config`, which would skip it. The container's codex home
holds only what prdash writes. On the host (`"sandbox": "none"`) the flag
stays, so your own `~/.codex/config.toml` is never read; the safety check
requires it there and refuses it in a container.

Each key was checked against codex 0.179.0 on 2026-12-19. The check ran
codex with an empty `CODEX_HOME`, a fake ChatGPT sign-in and both base URLs
pointed at a local logging server, and compared the requests it made with
and without each key:

| key | stops |
|---|---|
| `analytics.enabled = false` | `POST /codex/analytics-events/events` |
| `features.apps = false` | `POST /api/codex/ps/mcp` (sent with no auth header) and `GET /ps/plugins/suggested/codex` |
| `features.plugins = false` | `GET /ps/plugins/installed`, `GET /ps/plugins/suggested/codex` |
| `features.remote_plugin = false` | only `suggested`; covered by `plugins`, so not used |
| `--ignore-user-config` | makes codex skip `$CODEX_HOME/config.toml` entirely |

With the generated file, codex 0.179 calls only `GET /api/codex/accounts/check`,
`GET /api/codex/settings/user`, `GET /codex/models` and
`POST /codex/responses`, all through the proxy and all with the placeholder.
`codex features list` shows the feature flags and their defaults for the
installed version. Re-run the check when upgrading codex in the
Containerfile: rename a key and codex silently ignores it. The probe
scripts weren't kept; the method above is enough to redo it.

## Invariants: keep these when changing the code

1. A real token never reaches a container's environment, files or argv
   while the proxy is on. Tests: `TestRunClaudeBrokered`,
   `TestRunCodexBrokered`.
2. The broker forwards only requests whose every auth header is a live
   grant for the upstream in the path. Anything it can't vouch for is
   refused, never forwarded as is. Tests: `pkg/broker`.
3. Upstreams are https and fixed in code, not taken from config or from
   the request.
4. A grant never outlives its run: revoke on return, expiry at the run's
   deadline.
5. The broker never logs header values. Debug logs carry method and path
   only.
6. Placeholders come from `crypto/rand` (128 bits), so another container on
   the same network can't guess a live one.

## How to tell it's working

1. At startup: `token proxy listening url=http://192.168.64.1:<port>` (`https://` for an interactive codex session).
2. After each review: `token proxy grant ended upstream=anthropic
   requests=N refused=0` with N > 0, and the review succeeded. The
   container only had a placeholder, so a successful review with N > 0
   means its traffic went through the proxy.
3. `review -debug` logs each forwarded request's method and path. Use it to
   learn which endpoints each CLI calls.
4. Trouble signs:
   - `grant ended unused` means the engine never reached the proxy. It
     bypassed the base URL, or failed before calling the model.
   - `token proxy refused a request … why=…` means the CLI sent something
     without a valid placeholder, such as a header we don't handle or an
     endpoint called with a different credential.
   - A 401 from upstream in the engine's error means the swap or the path
     is wrong.
5. To check a placeholder can't be used directly, run
   `container run --rm -e CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-prdash-0000 prdash-engine:latest claude -p hi`.
   It should fail to authenticate.

## Status and open questions

- Proven against the real services on 2026-12-19: claude and codex
  reviews succeeded through the proxy, with no refusals once codex's
  config turned off plugins and apps. Claude calls only `POST /v1/messages`.
  On by default since then. With no engine in a container, review starts
  no proxy. An unsupported runtime is an error that points at
  `"token_proxy": false`.
- Proven on 2026-12-20: interactive claude and codex sessions through the
  proxy, codex over HTTPS with the per-run CA, each ending in exported
  patches. Review codex's paths moved from `/api/codex/...` to `/wham/...`
  with the route rename to `backend-api` (same upstream); the request list
  in "Codex's config file" predates that and should be rechecked on the
  next codex upgrade.
- Codex accepts the fake-signature JWTs, so it reads their claims without
  verifying them. A future codex that verifies them would break the
  proxy, not leak a token.
- Terms of service (as of 2026-12): OpenAI documents the ChatGPT-gateway
  setup. Anthropic bars subscription tokens in third-party tools. Here the
  client is still Claude Code, unmodified, with only the token swapped, but
  Anthropic hasn't explicitly said whether a subscription token may go
  through a gateway. Recheck the Claude Code "Legal and compliance" page if
  this changes.
- Not supported: runtimes other than Apple `container`. Podman or Docker
  would need their own way to find the host address.
- Considered and not used: NVIDIA OpenShell does the same placeholder
  swap, but it's a whole sandbox platform (Docker Desktop and a gateway
  service) that would replace prdash's container runner. Worth revisiting
  only if we want its network policy too.

## Adding an upstream or engine

Add the upstream to `engine.BrokerUpstreams` (https only). In
`containerSetup`, give the engine a placeholder from `broker.Placeholder`,
grant it with `grantExpiry(ctx)`, put only the placeholder in the
container, and point the CLI at `<broker URL>/<upstream>`. Then add a test
asserting the real token appears nowhere in the recorded env, argv or
stdin.
