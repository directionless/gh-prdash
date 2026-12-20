package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/persona"
)

const codexHelpText = `Run Codex non-interactively
      --dangerously-bypass-approvals-and-sandbox
      --skip-git-repo-check
      --ephemeral
      --ignore-user-config
      --ignore-rules
`

func fakeJWT(exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc(fmt.Appendf(nil, `{"exp":%d,"sub":"user"}`, exp.Unix())) + ".signature-part"
}

// writeAuth writes a ChatGPT-mode auth.json whose access token expires at
// exp, and returns that token.
func writeAuth(t *testing.T, dir string, exp time.Time) string {
	t.Helper()
	access := fakeJWT(exp)
	auth := map[string]any{
		"OPENAI_API_KEY": "sk-should-not-travel",
		"auth_mode":      "chatgpt",
		"last_refresh":   "2026-12-19T19:16:08Z",
		"tokens": map[string]any{
			"access_token": access, "id_token": "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.id-token-signature-123", "refresh_token": "real-refresh-secret",
			"account_id": "acct-1",
		},
	}
	data, err := json.Marshal(auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return access
}

// codexHome points CODEX_HOME at a fresh directory and clears the sign-in
// cache.
func codexHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	reset := func() {
		codexMu.Lock()
		codexCached = nil
		codexMu.Unlock()
		codexSecretsMu.Lock()
		codexSecrets = nil
		codexSecretsMu.Unlock()
	}
	reset()
	t.Cleanup(reset)
	return dir
}

func codexEngine(t *testing.T, cfg config.Engine) Engine {
	t.Helper()
	cfg.Name = "codex"
	engines := Resolve([]config.Engine{cfg})
	if len(engines) != 2 || !engines[1].IsCodex() {
		t.Fatalf("Resolve = %+v", engines)
	}
	return engines[1]
}

func TestResolveCodex(t *testing.T) {
	e := codexEngine(t, config.Engine{Model: "gpt-5", Jobs: 2})
	if !e.Builtin || e.Sandbox != SandboxContainer || e.Jobs != 2 {
		t.Fatalf("codex = %+v", e)
	}
	want := append(slices.Clone(builtinCodexCommand), "--model", "gpt-5", "--dangerously-bypass-approvals-and-sandbox", "-")
	if got := e.inner(persona.ContextDiff); !slices.Equal(got, want) {
		t.Errorf("inner = %q\nwant  %q", got, want)
	}
	e = codexEngine(t, config.Engine{Sandbox: "none"})
	want = append(slices.Clone(builtinCodexCommand), "--ignore-user-config", "--sandbox", "read-only", "-")
	if got := e.inner(persona.ContextRepo); !slices.Equal(got, want) {
		t.Errorf("none inner = %q\nwant  %q", got, want)
	}
}

func TestCodexArgvContainer(t *testing.T) {
	e := codexEngine(t, config.Engine{})
	argv := e.Argv(persona.ContextRepo, "/clone", "prdash-0000")
	i := slices.Index(argv, e.Image)
	if i < 0 || !slices.Contains(argv[:i], codexAuthVar) || slices.Contains(argv[:i], tokenVar) {
		t.Fatalf("argv = %q", argv)
	}
	if !slices.Equal(argv[i+1:i+5], []string{"sh", "-c", codexSetup, "sh"}) || argv[i+5] != "codex" {
		t.Errorf("argv after image = %q", argv[i+1:])
	}
}

func TestCheckCodex(t *testing.T) {
	base := []string{"codex", "exec", "--ephemeral", "--ignore-rules"}
	with := func(extra ...string) []string { return append(slices.Clone(base), extra...) }
	host := func(extra ...string) []string { return with(append([]string{"--ignore-user-config"}, extra...)...) }
	cases := map[string]struct {
		sandbox string
		argv    []string
		want    string // "" = passes
	}{
		"container":          {SandboxContainer, with("--dangerously-bypass-approvals-and-sandbox", "-"), ""},
		"container ignores":  {SandboxContainer, with("--ignore-user-config", "--dangerously-bypass-approvals-and-sandbox", "-"), "would skip the config"},
		"host read-only":     {SandboxNone, host("--sandbox", "read-only", "-m", "gpt-5", "-"), ""},
		"host = form":        {SandboxNone, host("--sandbox=read-only", "-"), ""},
		"host user config":   {SandboxNone, with("--sandbox", "read-only", "-"), "--ignore-user-config"},
		"host no sandbox":    {SandboxNone, host("-"), "--sandbox read-only"},
		"host workspace":     {SandboxNone, host("-s", "workspace-write", "-"), "workspace-write"},
		"host bypass":        {SandboxNone, host("--sandbox", "read-only", "--dangerously-bypass-approvals-and-sandbox", "-"), "only allowed in a container"},
		"prompt as argument": {SandboxContainer, with("review this"), "prompt on stdin"},
		"extra argument":     {SandboxContainer, with("review", "-"), `"review"`},
		"unknown flag":       {SandboxContainer, with("--full-auto", "-"), "--full-auto"},
		"config override":    {SandboxContainer, with("-c", "x=y", "-"), "-c"},
		"not exec":           {SandboxContainer, []string{"codex", "review", "-"}, "codex exec"},
		"no ephemeral":       {SandboxContainer, []string{"codex", "exec", "--ignore-rules", "-"}, "--ephemeral"},
		"value missing":      {SandboxContainer, with("--model", "-"), "needs a value"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			resetHelpCache(t)
			e := Engine{Name: "codex", Sandbox: tc.sandbox, Runtime: "container", Image: "img", Command: tc.argv}
			err := e.Check(t.Context(), (&fakeExec{help: codexHelpText}).run)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Check = %v, want an error mentioning %q", err, tc.want)
			}
		})
	}

	resetHelpCache(t)
	e := codexEngine(t, config.Engine{})
	if err := e.Check(t.Context(), (&fakeExec{help: "Run Codex\n  --ephemeral\n"}).run); err == nil || !strings.Contains(err.Error(), "codex is too old") {
		t.Errorf("old codex: %v", err)
	}
	e.Command = []string{"claude"}
	e.Name = "codex"
	if err := e.Check(t.Context(), (&fakeExec{help: goodHelp}).run); err == nil || !strings.Contains(err.Error(), "must run codex") {
		t.Errorf("codex running claude: %v", err)
	}
}

func TestCodexAuth(t *testing.T) {
	dir := codexHome(t)
	writeAuth(t, dir, time.Now().Add(5*24*time.Hour))
	f := &fakeExec{}
	got, err := codexAuth(t.Context(), f.run)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.recorded()) != 0 {
		t.Errorf("refreshed a fresh token: %+v", f.recorded())
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatal(err)
	}
	tokens := m["tokens"].(map[string]any)
	if _, ok := m["OPENAI_API_KEY"]; ok || tokens["refresh_token"] != codexNoRefresh || tokens["account_id"] != "acct-1" || m["last_refresh"] == nil {
		t.Errorf("container auth = %s", got)
	}
	if strings.Contains(got, "real-refresh-secret") || strings.Contains(got, "sk-should-not-travel") {
		t.Errorf("secret in container auth: %s", got)
	}
}

func TestCodexAuthRefreshes(t *testing.T) {
	dir := codexHome(t)
	writeAuth(t, dir, time.Now().Add(time.Hour))
	var calls []call
	run := func(_ context.Context, argv []string, d string, env []string, _ string) (string, error) {
		calls = append(calls, call{argv: argv, dir: d, env: env})
		writeAuth(t, dir, time.Now().Add(10*24*time.Hour))
		return "ok", nil
	}
	if _, err := codexAuth(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0].argv[len(calls[0].argv)-1] != "reply ok" || !slices.Contains(calls[0].argv, "read-only") || calls[0].dir == "" || calls[0].env != nil {
		t.Fatalf("calls = %+v", calls)
	}
	// Cached now: no second refresh or read.
	if _, err := codexAuth(t.Context(), run); err != nil || len(calls) != 1 {
		t.Fatalf("second call: %v, %d calls", err, len(calls))
	}
}

func TestCodexAuthErrors(t *testing.T) {
	stale := func(context.Context, []string, string, []string, string) (string, error) { return "ok", nil }
	dir := codexHome(t)
	if _, err := codexAuth(t.Context(), stale); err == nil || !strings.Contains(err.Error(), "codex login") {
		t.Errorf("no file: %v", err)
	}
	writeAuth(t, dir, time.Now().Add(time.Hour))
	if _, err := codexAuth(t.Context(), stale); err == nil || !strings.Contains(err.Error(), "didn't refresh") {
		t.Errorf("refresh didn't help: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"auth_mode":"apikey","OPENAI_API_KEY":"sk-x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := codexAuth(t.Context(), stale); err == nil || !strings.Contains(err.Error(), "not a ChatGPT account") {
		t.Errorf("api key mode: %v", err)
	}
}

func TestRunCodexContainer(t *testing.T) {
	resetHelpCache(t)
	dir := codexHome(t)
	access := writeAuth(t, dir, time.Now().Add(5*24*time.Hour))
	e := codexEngine(t, config.Engine{})
	f := &fakeExec{help: codexHelpText, out: "VERDICT: green\nleaked " + access + "\n"}
	out, err := e.Run(t.Context(), f.run, Request{Prompt: "review this", Context: persona.ContextDiff})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, access) || !strings.Contains(out, "leaked "+redacted) {
		t.Errorf("access token not scrubbed: %q", out)
	}
	c := f.recorded()[1]
	var auth string
	for _, kv := range c.env {
		if v, ok := strings.CutPrefix(kv, codexAuthVar+"="); ok {
			auth = v
		}
	}
	if !strings.Contains(auth, codexNoRefresh) || strings.Contains(auth, "real-refresh-secret") {
		t.Errorf("container auth = %q", auth)
	}
	if c.stdin != "review this" {
		t.Errorf("stdin = %q", c.stdin)
	}
	for _, a := range c.argv {
		if strings.Contains(a, access) {
			t.Error("token in argv")
		}
	}
}
