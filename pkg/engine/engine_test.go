package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/persona"
)

var claudeFlags = []string{
	"claude", "-p", "--restricted", "--strict-mcp-config", "--permission-prompts", "none",
	"--permission-mode", "dontAsk", "--no-session-persistence", "--output-format", "text",
}

func builtin(t *testing.T, cfg ...config.Engine) Engine {
	t.Helper()
	engines := Resolve(cfg)
	if len(engines) == 0 || engines[0].Name != "claude" {
		t.Fatalf("Resolve = %+v, want claude first", engines)
	}
	return engines[0]
}

func TestResolve(t *testing.T) {
	got := Resolve(nil)
	if len(got) != 1 {
		t.Fatalf("Resolve(nil) = %+v, want one engine", got)
	}
	c := got[0]
	if c.Name != "claude" || c.Sandbox != "container" || c.Image != "prdash-engine:latest" ||
		c.Runtime != "container" || !c.Builtin || c.Model != "" || c.Jobs != 1 {
		t.Errorf("built-in = %+v", c)
	}
	if !slices.Equal(c.Command, claudeFlags) {
		t.Errorf("Command = %q", c.Command)
	}
	if !c.IsClaude() {
		t.Error("built-in is not IsClaude")
	}

	got = Resolve([]config.Engine{
		{Name: "ollama", Model: "llama3", Command: []string{"ollama", "run", "llama3"}},
		{Name: "claude", Sandbox: "none", Model: "opus", RepoArgs: []string{"--x"}, Jobs: 2},
	})
	if got[0].Jobs != 2 || got[1].Jobs != 1 {
		t.Errorf("jobs = %d, %d, want 2, 1", got[0].Jobs, got[1].Jobs)
	}
	if len(got) != 2 {
		t.Fatalf("Resolve = %+v, want two engines", got)
	}
	c = got[0]
	if c.Name != "claude" || c.Sandbox != "none" || c.Model != "opus" || !c.Builtin ||
		c.Runtime != "container" || c.Image != "prdash-engine:latest" {
		t.Errorf("overridden built-in = %+v", c)
	}
	if !slices.Equal(c.Command, claudeFlags) || !slices.Equal(c.RepoArgs, []string{"--x"}) {
		t.Errorf("overridden built-in Command = %q RepoArgs = %q", c.Command, c.RepoArgs)
	}
	o := got[1]
	if o.Name != "ollama" || o.Builtin || o.IsClaude() || o.Sandbox != "container" ||
		o.Runtime != "container" || o.Image != "prdash-engine:latest" {
		t.Errorf("ollama = %+v", o)
	}

	got = Resolve([]config.Engine{{Name: "claude", Command: []string{"/opt/bin/claude", "-p"}, Runtime: "podman", Image: "img:1"}})
	c = got[0]
	if !slices.Equal(c.Command, []string{"/opt/bin/claude", "-p"}) || !c.IsClaude() || !c.Builtin ||
		c.Runtime != "podman" || c.Image != "img:1" || c.Sandbox != "container" {
		t.Errorf("claude with command = %+v", c)
	}
}

func checkNoSecrets(t *testing.T, argv []string) {
	t.Helper()
	for _, a := range argv {
		if strings.Contains(a, "ANTHROPIC_API_KEY") || strings.Contains(a, "=") && strings.Contains(a, "TOKEN") {
			t.Errorf("argv element %q carries a secret", a)
		}
	}
}

func TestArgvContainerRepo(t *testing.T) {
	e := builtin(t, config.Engine{Name: "claude", Model: "opus"})
	got := e.Argv(persona.ContextRepo, "/tmp/clone", "prdash-0123abcd")
	want := []string{
		"container", "run", "--rm", "-i", "--name", "prdash-0123abcd",
		"-e", "CLAUDE_CODE_OAUTH_TOKEN", "-v", "/tmp/clone:/work", "-w", "/work",
		"prdash-engine:latest",
	}
	want = append(want, claudeFlags...)
	want = append(want, "--model", "opus", "--tools", "Read,Grep,Glob,Bash")
	if !slices.Equal(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
	checkNoSecrets(t, got)
}

func TestArgvContainerDiff(t *testing.T) {
	e := builtin(t, config.Engine{Name: "claude", DiffArgs: []string{"--effort", "high"}})
	got := e.Argv(persona.ContextDiff, "", "prdash-0123abcd")
	want := []string{
		"container", "run", "--rm", "-i", "--name", "prdash-0123abcd",
		"-e", "CLAUDE_CODE_OAUTH_TOKEN", "-w", "/tmp",
		"prdash-engine:latest",
	}
	want = append(want, claudeFlags...)
	want = append(want, "--tools", "Read,Grep,Glob,Bash", "--effort", "high")
	if !slices.Equal(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
	checkNoSecrets(t, got)
}

func TestArgvContainerOther(t *testing.T) {
	engines := Resolve([]config.Engine{{Name: "ollama", Command: []string{"ollama", "run", "llama3"}, RepoArgs: []string{"--r"}, Image: "ollama:1"}})
	got := engines[1].Argv(persona.ContextRepo, "/c", "prdash-00000000")
	want := []string{
		"container", "run", "--rm", "-i", "--name", "prdash-00000000",
		"-v", "/c:/work", "-w", "/work", "ollama:1", "ollama", "run", "llama3", "--r",
	}
	if !slices.Equal(got, want) {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
}

func TestArgvNone(t *testing.T) {
	e := builtin(t, config.Engine{Name: "claude", Sandbox: "none"})
	got := e.Argv(persona.ContextDiff, "", "prdash-0123abcd")
	want := append(slices.Clone(claudeFlags), "--tools", "")
	if !slices.Equal(got, want) {
		t.Errorf("diff argv =\n%q\nwant\n%q", got, want)
	}
	checkNoSecrets(t, got)

	got = e.Argv(persona.ContextRepo, "/tmp/clone", "prdash-0123abcd")
	want = append(slices.Clone(claudeFlags), "--tools", "Read,Grep,Glob")
	if !slices.Equal(got, want) {
		t.Errorf("repo argv =\n%q\nwant\n%q", got, want)
	}
	checkNoSecrets(t, got)
}

func TestEnvContainer(t *testing.T) {
	vars := map[string]string{
		"PATH":                    "/usr/bin",
		"HOME":                    "/h",
		"ANTHROPIC_API_KEY":       "sk-ant-secret",
		"GH_TOKEN":                "ghp_secret",
		"CLAUDE_CODE_OAUTH_TOKEN": "oauth-secret",
	}
	getenv := func(k string) string { return vars[k] }
	e := builtin(t)
	got, err := e.Env(getenv)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"PATH=/usr/bin", "HOME=/h", "CLAUDE_CODE_OAUTH_TOKEN=oauth-secret"}
	if !slices.Equal(got, want) {
		t.Errorf("Env = %q, want %q", got, want)
	}

	delete(vars, "CLAUDE_CODE_OAUTH_TOKEN")
	_, err = e.Env(getenv)
	if err == nil || !strings.Contains(err.Error(), "claude setup-token") || !strings.Contains(err.Error(), "op.env") {
		t.Errorf("Env without token: err = %v", err)
	}

	// Another engine in a container gets no token, and doesn't need one.
	vars["CLAUDE_CODE_OAUTH_TOKEN"] = "oauth-secret"
	other := Resolve([]config.Engine{{Name: "ollama", Command: []string{"ollama"}}})[1]
	got, err = other.Env(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"PATH=/usr/bin", "HOME=/h"}; !slices.Equal(got, want) {
		t.Errorf("ollama Env = %q, want %q", got, want)
	}
}

func TestEnvNone(t *testing.T) {
	e := builtin(t, config.Engine{Name: "claude", Sandbox: "none"})
	got, err := e.Env(func(string) string { return "" })
	if err != nil || got != nil {
		t.Errorf("Env = %q, %v; want nil (inherit), nil", got, err)
	}
}
