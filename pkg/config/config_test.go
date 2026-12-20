package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:8765" {
		t.Errorf("Listen = %q", cfg.Listen)
	}
	if cfg.RefreshEvery != 5*time.Minute {
		t.Errorf("RefreshEvery = %v", cfg.RefreshEvery)
	}
	if cfg.CopilotLogin != "copilot-pull-request-reviewer" {
		t.Errorf("CopilotLogin = %q", cfg.CopilotLogin)
	}
	if len(cfg.Repos) != 1 || cfg.Repos[0].String() != "a/b" {
		t.Fatalf("Repos = %+v", cfg.Repos)
	}
	if cfg.Repos[0].Owner != "a" || cfg.Repos[0].Name != "b" {
		t.Errorf("Owner/Name = %q/%q", cfg.Repos[0].Owner, cfg.Repos[0].Name)
	}
	if cfg.Repos[0].CLACheck != nil {
		t.Errorf("CLACheck = %v, want nil", cfg.Repos[0].CLACheck)
	}
}

func TestLoadCLACheck(t *testing.T) {
	cfg, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b","cla_check":"^EasyCLA$"}],"refresh_minutes":2,"ignore_logins":["dependabot"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Repos[0].CLACheck == nil || !cfg.Repos[0].CLACheck.MatchString("EasyCLA") {
		t.Errorf("CLACheck = %v", cfg.Repos[0].CLACheck)
	}
	if cfg.RefreshEvery != 2*time.Minute {
		t.Errorf("RefreshEvery = %v", cfg.RefreshEvery)
	}
	if len(cfg.IgnoreLogins) != 1 || cfg.IgnoreLogins[0] != "dependabot" {
		t.Errorf("IgnoreLogins = %v", cfg.IgnoreLogins)
	}
}

func TestLoadRejects(t *testing.T) {
	tests := []struct {
		name, body, want string
	}{
		{"no repos", `{"repos":[]}`, "repos"},
		{"no slash", `{"repos":[{"repo":"noslash"}]}`, "noslash"},
		{"too many slashes", `{"repos":[{"repo":"a/b/c"}]}`, "a/b/c"},
		{"bad regexp", `{"repos":[{"repo":"a/b","cla_check":"("}]}`, "cla_check"},
		{"non-loopback", `{"repos":[{"repo":"a/b"}],"listen":"0.0.0.0:8765"}`, "loopback"},
		{"no host", `{"repos":[{"repo":"a/b"}],"listen":":8765"}`, "loopback"},
		{"zero refresh", `{"repos":[{"repo":"a/b"}],"refresh_minutes":0}`, "refresh_minutes"},
		{"duplicate repo", `{"repos":[{"repo":"a/b"},{"repo":"a/c"},{"repo":"A/B"}]}`, "duplicate"},
		{"unknown field", `{"repos":[{"repo":"a/b"}],"bogus":1}`, "bogus"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(writeConfig(t, tt.body))
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}
}

func TestLoadAcceptsLoopback(t *testing.T) {
	for _, l := range []string{"127.0.0.1:9000", "[::1]:9000", "localhost:9000"} {
		body := `{"repos":[{"repo":"a/b"}],"listen":"` + l + `"}`
		if _, err := Load(writeConfig(t, body)); err != nil {
			t.Errorf("%s: %v", l, err)
		}
	}
}

func TestExampleConfigLoads(t *testing.T) {
	if _, err := Load("../../config.example.json"); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x")
	p, err := DefaultPath()
	if err != nil || p != "/x/prdash/config.json" {
		t.Errorf("got %q, %v", p, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/h")
	p, err = DefaultPath()
	if err != nil || p != "/h/.config/prdash/config.json" {
		t.Errorf("got %q, %v", p, err)
	}
}

func TestReviewDefaults(t *testing.T) {
	p := writeConfig(t, `{"repos":[{"repo":"a/b"}]}`)
	cfg, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreURL != "" {
		t.Errorf("StoreURL = %q", cfg.StoreURL)
	}
	if want := filepath.Join(filepath.Dir(p), "personas"); cfg.PersonasDir != want {
		t.Errorf("PersonasDir = %q, want %q", cfg.PersonasDir, want)
	}
	if cfg.ReviewTimeout != 10*time.Minute {
		t.Errorf("ReviewTimeout = %v", cfg.ReviewTimeout)
	}
	if len(cfg.Engines) != 0 {
		t.Errorf("Engines = %+v", cfg.Engines)
	}
}

func TestReviewFields(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b"}],
		"store":{"url":"git@example.com:me/reviews.git"},
		"personas_dir":"~/p",
		"review_timeout_minutes":3,
		"engines":[
			{"name":"claude","model":"opus","sandbox":"none","runtime":"podman","image":"img:1","diff_args":["--x"],"repo_args":["--y"]},
			{"name":"ollama","model":"llama3","command":["ollama","run","{model}"],"sandbox":"container"}
		]}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StoreURL != "git@example.com:me/reviews.git" {
		t.Errorf("StoreURL = %q", cfg.StoreURL)
	}
	if cfg.PersonasDir != filepath.Join(home, "p") {
		t.Errorf("PersonasDir = %q", cfg.PersonasDir)
	}
	if cfg.ReviewTimeout != 3*time.Minute {
		t.Errorf("ReviewTimeout = %v", cfg.ReviewTimeout)
	}
	if len(cfg.Engines) != 2 {
		t.Fatalf("Engines = %+v", cfg.Engines)
	}
	c := cfg.Engines[0]
	if c.Name != "claude" || c.Model != "opus" || c.Sandbox != "none" || c.Runtime != "podman" || c.Image != "img:1" ||
		c.Command != nil || len(c.DiffArgs) != 1 || c.DiffArgs[0] != "--x" || len(c.RepoArgs) != 1 || c.RepoArgs[0] != "--y" {
		t.Errorf("claude = %+v", c)
	}
	o := cfg.Engines[1]
	if o.Name != "ollama" || o.Model != "llama3" || o.Sandbox != "container" || len(o.Command) != 3 || o.Command[0] != "ollama" {
		t.Errorf("ollama = %+v", o)
	}
}

func TestEngineValidation(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"bad name":      {`"engines":[{"name":"../x","command":["x"]}]`, "../x"},
		"upper name":    {`"engines":[{"name":"Claude"}]`, "Claude"},
		"dot name":      {`"engines":[{"name":"my.llm","command":["x"]}]`, "my.llm"},
		"duplicate":     {`"engines":[{"name":"a","command":["x"]},{"name":"a","command":["x"]}]`, `"a"`},
		"bad sandbox":   {`"engines":[{"name":"a","command":["x"],"sandbox":"vm"}]`, "vm"},
		"no command":    {`"engines":[{"name":"ollama"}]`, "ollama"},
		"zero timeout":  {`"review_timeout_minutes":0`, "review_timeout_minutes"},
		"claude no cmd": {`"engines":[{"name":"claude","sandbox":"vm"}]`, "vm"},
		"negative jobs": {`"engines":[{"name":"claude","jobs":-1}]`, "jobs"},
		"too many jobs": {`"engines":[{"name":"claude","jobs":17}]`, "jobs"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b"}],`+tc.body+`}`))
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not mention %q", err, tc.want)
			}
		})
	}
}

func TestEngineJobs(t *testing.T) {
	cfg, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b"}],"engines":[{"name":"claude","jobs":2}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Engines[0].Jobs != 2 || cfg.Engines[0].Off {
		t.Fatalf("jobs = %d, want 2", cfg.Engines[0].Jobs)
	}
	cfg, err = Load(writeConfig(t, `{"repos":[{"repo":"a/b"}],"engines":[{"name":"claude","jobs":0},{"name":"codex"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Engines[0].Off || cfg.Engines[1].Off {
		t.Fatalf("engines = %+v", cfg.Engines)
	}
}

func TestTokenProxyDefault(t *testing.T) {
	for body, want := range map[string]bool{
		`{"repos":[{"repo":"a/b"}]}`:                     true,
		`{"repos":[{"repo":"a/b"}],"token_proxy":true}`:  true,
		`{"repos":[{"repo":"a/b"}],"token_proxy":false}`: false,
	} {
		cfg, err := Load(writeConfig(t, body))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.TokenProxy != want {
			t.Errorf("%s: TokenProxy = %v", body, cfg.TokenProxy)
		}
	}
}

// codex, like claude, has a built-in command.
func TestCodexNeedsNoCommand(t *testing.T) {
	if _, err := Load(writeConfig(t, `{"repos":[{"repo":"a/b"}],"engines":[{"name":"codex"}]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestValidName(t *testing.T) {
	for _, s := range []string{"slop", "a-b_1"} {
		if !ValidName(s) {
			t.Errorf("ValidName(%q) = false", s)
		}
	}
	for _, s := range []string{"", "-a", "A", "a/b", "a.b"} {
		if ValidName(s) {
			t.Errorf("ValidName(%q) = true", s)
		}
	}
}
