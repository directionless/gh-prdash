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
