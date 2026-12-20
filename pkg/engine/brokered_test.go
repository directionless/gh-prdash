package engine

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/persona"
)

type fakeBroker struct {
	grants  map[string][2]string // placeholder → upstream, real
	expires time.Time
	revoked int
}

func (f *fakeBroker) URL() string { return "http://192.168.64.1:4567" }

func (f *fakeBroker) Grant(upstream, placeholder, token string, expires time.Time) (func(), error) {
	f.expires = expires
	if f.grants == nil {
		f.grants = map[string][2]string{}
	}
	f.grants[placeholder] = [2]string{upstream, token}
	return func() { f.revoked++ }, nil
}

func envValue(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

func TestRunClaudeBrokered(t *testing.T) {
	resetHelpCache(t)
	t.Setenv(tokenVar, "sk-ant-oat01-real-secret-token")
	e := Resolve(nil)[0]
	f := &fakeExec{help: goodHelp, out: "VERDICT: green\n"}
	b := &fakeBroker{}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Minute)
	defer cancel()
	if _, err := e.Run(ctx, f.run, Request{Prompt: "p", Context: persona.ContextDiff, Broker: b}); err != nil {
		t.Fatal(err)
	}
	if d, _ := ctx.Deadline(); !b.expires.Equal(d) {
		t.Errorf("grant expires %v, want the run's deadline %v", b.expires, d)
	}
	c := f.recorded()[1]
	ph := envValue(c.env, tokenVar)
	if !strings.HasPrefix(ph, claudePlaceholderPrefix) || strings.Contains(strings.Join(c.env, " "), "real-secret") {
		t.Fatalf("env = %q", c.env)
	}
	if g := b.grants[ph]; g != [2]string{upstreamAnthropic, "sk-ant-oat01-real-secret-token"} {
		t.Errorf("grant = %q", g)
	}
	if envValue(c.env, baseURLVar) != "http://192.168.64.1:4567/anthropic" || envValue(c.env, quietVar) != "1" {
		t.Errorf("env = %q", c.env)
	}
	if !slices.Contains(c.argv, baseURLVar) || !slices.Contains(c.argv, quietVar) {
		t.Errorf("argv = %q", c.argv)
	}
	if b.revoked != 1 {
		t.Errorf("revoked %d times", b.revoked)
	}
}

func TestRunCodexBrokered(t *testing.T) {
	resetHelpCache(t)
	dir := codexHome(t)
	access := writeAuth(t, dir, time.Now().Add(5*24*time.Hour))
	e := codexEngine(t, config.Engine{})
	f := &fakeExec{help: codexHelpText, out: "VERDICT: green\n"}
	b := &fakeBroker{}
	if _, err := e.Run(t.Context(), f.run, Request{Prompt: "p", Context: persona.ContextDiff, Broker: b}); err != nil {
		t.Fatal(err)
	}
	c := f.recorded()[1]
	auth := envValue(c.env, codexAuthVar)
	if strings.Contains(auth, access) || strings.Contains(auth, "real-refresh-secret") {
		t.Fatalf("real token in container auth: %s", auth)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(auth), &m); err != nil {
		t.Fatal(err)
	}
	tokens := m["tokens"].(map[string]any)
	ph := tokens["access_token"].(string)
	// Same header and claims, different signature.
	if ph[:strings.LastIndexByte(ph, '.')] != access[:strings.LastIndexByte(access, '.')] {
		t.Errorf("claims changed: %s", ph)
	}
	if g := b.grants[ph]; g != [2]string{upstreamOpenAI, access} {
		t.Errorf("grant = %q", g)
	}
	if strings.HasSuffix(tokens["id_token"].(string), "id-token-signature-123") || tokens["refresh_token"] != codexNoRefresh {
		t.Errorf("tokens = %v", tokens)
	}
	if cfg := envValue(c.env, codexConfigVar); cfg != codexConfig(b.URL()) {
		t.Errorf("config = %q", cfg)
	}
	if i := slices.Index(c.argv, "codex"); i < 0 || slices.Contains(c.argv[i:], "-c") || slices.Contains(c.argv, "--ignore-user-config") {
		t.Errorf("argv = %q", c.argv)
	}
	if b.revoked != 1 {
		t.Errorf("revoked %d times", b.revoked)
	}
}

func TestBrokerHost(t *testing.T) {
	f := &fakeExec{out: `[{"status":{"ipv4Subnet":"192.168.64.0\/24","ipv4Gateway":"192.168.64.1"},"id":"default"}]`}
	host, err := BrokerHost(t.Context(), f.run, "container")
	if err != nil || host != "192.168.64.1" {
		t.Fatalf("%q, %v", host, err)
	}
	if !slices.Equal(f.recorded()[0].argv, []string{"container", "network", "inspect", "default"}) {
		t.Errorf("argv = %q", f.recorded()[0].argv)
	}
	if _, err := BrokerHost(t.Context(), f.run, "podman"); err == nil {
		t.Error("podman accepted")
	}
	f = &fakeExec{out: `[]`}
	if _, err := BrokerHost(t.Context(), f.run, "container"); err == nil {
		t.Error("no network accepted")
	}
}

// The exact files codex was checked against (docs/token-proxy.md): a change
// here needs checking against codex again.
func TestCodexConfig(t *testing.T) {
	want := `
[analytics]
enabled = false

[features]
apps = false
plugins = false
`
	if got := codexConfig(""); got != want {
		t.Errorf("no broker:\n%s", got)
	}
	want = `model_provider = "prdash"
chatgpt_base_url = "http://192.168.64.1:4567/backend-api/"

[analytics]
enabled = false

[features]
apps = false
plugins = false

[model_providers.prdash]
name = "prdash"
base_url = "http://192.168.64.1:4567/backend-api/codex"
wire_api = "responses"
requires_openai_auth = true
`
	if got := codexConfig("http://192.168.64.1:4567"); got != want {
		t.Errorf("broker:\n%s", got)
	}
}

func TestCodexInteractiveConfig(t *testing.T) {
	got := codexInteractiveConfig("http://192.168.64.1:4567", false)
	for _, want := range []string{
		`openai_base_url = "http://192.168.64.1:4567/backend-api/codex"`,
		`chatgpt_base_url = "http://192.168.64.1:4567/backend-api/"`,
		"[analytics]\nenabled = false",
		"apps = false\nplugins = false",
		"[projects.\"/work\"]\ntrust_level = \"trusted\"",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("config lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "model_provider") {
		t.Errorf("interactive config has a custom provider:\n%s", got)
	}
	if plain := codexInteractiveConfig("", false); strings.Contains(plain, "base_url") || !strings.Contains(plain, "trust_level") {
		t.Errorf("config without a broker:\n%s", plain)
	}
}
