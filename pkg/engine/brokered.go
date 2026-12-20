package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/directionless/gh-prdash/pkg/broker"
)

// Broker hands out placeholders for sign-in tokens: pkg/broker's Broker.
// With one, a container gets a placeholder and the broker's URL, never a
// real token.
type Broker interface {
	URL() string
	Grant(upstream, placeholder, token string, expires time.Time) (revoke func(), err error)
}

// Broker upstreams: the services the engines' tokens are for.
const (
	upstreamAnthropic = "anthropic"
	upstreamOpenAI    = "openai"
)

// BrokerUpstreams are the broker's upstreams, by name.
var BrokerUpstreams = map[string]string{
	upstreamAnthropic: "https://api.anthropic.com",
	upstreamOpenAI:    "https://chatgpt.com/backend-api",
}

const (
	baseURLVar = "ANTHROPIC_BASE_URL"
	// quietVar stops Claude Code's telemetry and update checks, which go
	// straight to their own hosts and would only carry the placeholder.
	quietVar = "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"
	// claudePlaceholderPrefix keeps the shape of a setup-token token, in
	// case Claude Code checks it.
	claudePlaceholderPrefix = "sk-ant-oat01-prdash-"
	codexProvider           = "prdash"
)

// defaultGrantTTL bounds a grant when the run has no deadline. Reviews
// always have one (review_timeout_minutes).
const defaultGrantTTL = 30 * time.Minute

// grantExpiry is when a run's placeholders stop working: the run's own
// deadline, after which its container is stopped anyway.
func grantExpiry(ctx context.Context) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d
	}
	return time.Now().Add(defaultGrantTTL)
}

// launch is what Run adds to a container's command line for one run.
type launch struct {
	vars []string // env names passed into the container; values are in the runtime's env
	args []string // engine args, before codex's final "-"
}

// containerSetup returns the runtime's environment and the launch extras
// for one container run, and a cleanup that revokes any grants. Without a
// broker, claude gets its real token and codex a copy of its sign-in with
// no refresh token. With one, each gets a placeholder granted for the run
// and is pointed at the broker.
func (e Engine) containerSetup(ctx context.Context, run Exec, b Broker, env []string) ([]string, launch, func(), error) {
	var l launch
	noop := func() {}
	switch {
	case e.IsClaude() && b != nil:
		i := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, tokenVar+"=") })
		if i < 0 {
			return nil, l, noop, errNoToken
		}
		ph, err := broker.Placeholder(claudePlaceholderPrefix)
		if err != nil {
			return nil, l, noop, err
		}
		revoke, err := b.Grant(upstreamAnthropic, ph, strings.TrimPrefix(env[i], tokenVar+"="), grantExpiry(ctx))
		if err != nil {
			return nil, l, noop, err
		}
		env = slices.Clone(env)
		env[i] = tokenVar + "=" + ph
		env = append(env, baseURLVar+"="+b.URL()+"/"+upstreamAnthropic, quietVar+"=1")
		l.vars = []string{baseURLVar, quietVar}
		return env, l, revoke, nil

	case e.IsCodex():
		auth, err := codexAuth(ctx, run)
		if err != nil {
			return nil, l, noop, err
		}
		cleanup := noop
		if b != nil {
			var token, ph string
			if auth, token, ph, err = brokeredCodexAuth(auth); err != nil {
				return nil, l, noop, err
			}
			if cleanup, err = b.Grant(upstreamOpenAI, ph, token, grantExpiry(ctx)); err != nil {
				return nil, l, noop, err
			}
			l.args = codexBrokerArgs(b.URL())
		}
		return append(env, codexAuthVar+"="+auth), l, cleanup, nil
	}
	return env, l, noop, nil
}

// brokeredCodexAuth replaces the JWTs' signatures in a container auth.json:
// codex can still read their claims (expiry, account, plan), but OpenAI
// won't accept them. The access token's new signature is a fresh
// placeholder, so the whole token is the broker's key for the real one.
func brokeredCodexAuth(auth string) (out, token, placeholder string, err error) {
	var m map[string]any
	if err := json.Unmarshal([]byte(auth), &m); err != nil {
		return "", "", "", fmt.Errorf("codex sign-in: %w", err)
	}
	tokens, _ := m["tokens"].(map[string]any)
	token, _ = tokens["access_token"].(string)
	for _, field := range []string{"access_token", "id_token"} {
		tok, _ := tokens[field].(string)
		if tok == "" {
			continue
		}
		i := strings.LastIndexByte(tok, '.')
		if i < 0 {
			return "", "", "", fmt.Errorf("codex sign-in: %s is not a JWT", field)
		}
		sig, err := broker.Placeholder("prdash")
		if err != nil {
			return "", "", "", err
		}
		tokens[field] = tok[:i+1] + sig
	}
	placeholder, _ = tokens["access_token"].(string)
	if token == "" || placeholder == token {
		return "", "", "", errors.New("codex sign-in has no access token")
	}
	data, err := json.Marshal(m)
	if err != nil {
		return "", "", "", fmt.Errorf("encode codex sign-in: %w", err)
	}
	return string(data), token, placeholder, nil
}

// codexBrokerArgs point codex at the broker: a model provider that uses the
// ChatGPT sign-in and the broker's Codex endpoint, and the broker for the
// rest of the ChatGPT backend.
func codexBrokerArgs(base string) []string {
	root := base + "/" + upstreamOpenAI
	return []string{
		"-c", "model_provider=" + quote(codexProvider),
		"-c", "model_providers." + codexProvider + `={name=` + quote(codexProvider) +
			`, base_url=` + quote(root+"/codex") + `, wire_api="responses", requires_openai_auth=true}`,
		"-c", "chatgpt_base_url=" + quote(root+"/"),
	}
}

// quote is a TOML basic string. The values are prdash's own (URLs and
// names), so only quotes and backslashes need escaping.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// BrokerHost is the address containers of runtime reach the host on: the
// container network's gateway. Only Apple's container runtime is known.
func BrokerHost(ctx context.Context, run Exec, runtime string) (string, error) {
	if !strings.EqualFold(filepath.Base(runtime), defaultRuntime) {
		return "", fmt.Errorf("token proxy: finding the host address isn't supported for runtime %q", runtime)
	}
	out, err := run(ctx, []string{runtime, "network", "inspect", "default"}, "", nil, "")
	if err != nil {
		return "", fmt.Errorf("token proxy: inspect the container network: %w", err)
	}
	var nets []struct {
		Status struct {
			Gateway string `json:"ipv4Gateway"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &nets); err != nil {
		return "", fmt.Errorf("token proxy: parse the container network: %w", err)
	}
	if len(nets) == 0 || net.ParseIP(nets[0].Status.Gateway) == nil {
		return "", errors.New("token proxy: the container network has no IPv4 gateway; is `container system start` running?")
	}
	return nets[0].Status.Gateway, nil
}
