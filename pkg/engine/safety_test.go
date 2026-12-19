package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/directionless/gh-prdash/pkg/config"
)

const goodHelp = `Usage: claude [options]
  --restricted            restrict tools
  --tools <tools...>      tools to allow
  --strict-mcp-config     only MCP servers from --mcp-config
  --permission-prompts    how to prompt
`

// call is one recorded Exec call.
type call struct {
	argv  []string
	dir   string
	env   []string
	stdin string
}

// fakeExec records calls and answers --help with help, everything else with out.
type fakeExec struct {
	mu        sync.Mutex
	calls     []call
	help, out string
	// block, when set, makes non-help, non-stop calls wait for ctx.
	block bool
}

func (f *fakeExec) run(ctx context.Context, argv []string, dir string, env []string, stdin string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{slices.Clone(argv), dir, slices.Clone(env), stdin})
	f.mu.Unlock()
	switch {
	case slices.Contains(argv, "--help"):
		return f.help, nil
	case len(argv) > 1 && argv[1] == "stop":
		return "", nil
	case f.block:
		<-ctx.Done()
		return "", errors.New("signal: killed")
	}
	return f.out, nil
}

func (f *fakeExec) recorded() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// resetHelpCache makes each test run --help afresh.
func resetHelpCache(t *testing.T) {
	t.Helper()
	helpOK.Clear()
	t.Cleanup(helpOK.Clear)
}

func TestCheck(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Engine
		help string
		want string // "" = no error; else a substring of the error
	}{
		{"good", config.Engine{Name: "claude"}, goodHelp, ""},
		{"good none", config.Engine{Name: "claude", Sandbox: "none"}, goodHelp, ""},
		{"help missing restricted", config.Engine{Name: "claude"}, strings.ReplaceAll(goodHelp, "--restricted", "--other"), "--restricted"},
		{"bare", config.Engine{Name: "claude", DiffArgs: []string{"--bare"}}, goodHelp, "--bare"},
		{"skip permissions", config.Engine{Name: "claude", RepoArgs: []string{"--dangerously-skip-permissions"}}, goodHelp, "--dangerously-skip-permissions"},
		{"allow skip permissions", config.Engine{Name: "claude", Command: []string{"claude", "--allow-dangerously-skip-permissions"}}, goodHelp, "--allow-dangerously-skip-permissions"},
		{"bypass", config.Engine{Name: "claude", RepoArgs: []string{"--permission-mode=bypassPermissions"}}, goodHelp, "bypassPermissions"},
		{"tools Write", config.Engine{Name: "claude", DiffArgs: []string{"--tools", "Read,Write"}}, goodHelp, "Write"},
		{"tools= WebFetch", config.Engine{Name: "claude", DiffArgs: []string{"--tools=Read WebFetch"}}, goodHelp, "WebFetch"},
		{"bash without container", config.Engine{Name: "claude", Sandbox: "none", RepoArgs: []string{"--tools", "Bash"}}, goodHelp, "Bash"},
		// --tools is variadic: bare words after it are more tools.
		{"variadic bash after empty tools", config.Engine{Name: "claude", Sandbox: "none", DiffArgs: []string{"Bash"}}, goodHelp, "Bash"},
		{"variadic write", config.Engine{Name: "claude", RepoArgs: []string{"--tools", "Read", "Write"}}, goodHelp, "Write"},
		{"variadic after tools=", config.Engine{Name: "claude", RepoArgs: []string{"--tools=Read", "Edit"}}, goodHelp, "Edit"},
		{"flag after tools ends it", config.Engine{Name: "claude", RepoArgs: []string{"--tools", "Read", "--effort", "high"}}, goodHelp, ""},
		{"bash in custom command without container", config.Engine{Name: "claude", Sandbox: "none", Command: []string{"claude", "-p", "--tools", "Read,Bash"}}, goodHelp, "Bash"},
		// Only a non-builtin engine running claude can lack --tools: the
		// built-in always gets derived tool args.
		{"custom claude command without tools", config.Engine{Name: "myclaude", Command: []string{"/usr/local/bin/claude", "-p"}}, goodHelp, "must name its tools"},
		{"custom claude command with empty tools", config.Engine{Name: "myclaude", Command: []string{"claude", "-p", "--tools="}}, goodHelp, ""},
		{"allowedTools", config.Engine{Name: "claude", RepoArgs: []string{"--allowedTools", "Bash(git:*)"}}, goodHelp, "--allowedTools"},
		{"allowed-tools=", config.Engine{Name: "claude", DiffArgs: []string{"--allowed-tools=Read"}}, goodHelp, "--allowed-tools"},
		{"disallowedTools", config.Engine{Name: "claude", DiffArgs: []string{"--disallowedTools", "Bash"}}, goodHelp, "--disallowedTools"},
		{"disallowed-tools", config.Engine{Name: "claude", RepoArgs: []string{"--disallowed-tools", "Grep"}}, goodHelp, "--disallowed-tools"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetHelpCache(t)
			var e Engine
			for _, r := range Resolve([]config.Engine{tt.cfg}) {
				if r.Name == tt.cfg.Name {
					e = r
				}
			}
			f := &fakeExec{help: tt.help}
			err := e.Check(t.Context(), f.run)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Check = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Check = %v, want an error mentioning %q", err, tt.want)
			}
		})
	}
}

func TestCheckHelpArgv(t *testing.T) {
	resetHelpCache(t)
	e := Resolve(nil)[0]
	f := &fakeExec{help: goodHelp}
	if err := e.Check(t.Context(), f.run); err != nil {
		t.Fatal(err)
	}
	calls := f.recorded()
	if len(calls) != 1 {
		t.Fatalf("calls = %+v, want one", calls)
	}
	a := calls[0].argv
	if len(a) != 9 || !slices.Equal(a[:5], []string{"container", "run", "--rm", "-i", "--name"}) ||
		!strings.HasPrefix(a[5], "prdash-") || !slices.Equal(a[6:], []string{"prdash-engine:latest", "claude", "--help"}) {
		t.Errorf("help argv = %q", a)
	}
	for _, kv := range calls[0].env {
		if strings.HasPrefix(kv, "CLAUDE_CODE_OAUTH_TOKEN=") {
			t.Errorf("help run got the token")
		}
	}

	// Cached: a second check runs nothing.
	if err := e.Check(t.Context(), f.run); err != nil {
		t.Fatal(err)
	}
	if n := len(f.recorded()); n != 1 {
		t.Errorf("second Check made %d calls in total, want 1 (cached)", n)
	}

	none := Resolve([]config.Engine{{Name: "claude", Sandbox: "none"}})[0]
	if err := none.Check(t.Context(), f.run); err != nil {
		t.Fatal(err)
	}
	calls = f.recorded()
	if got := calls[len(calls)-1].argv; !slices.Equal(got, []string{"claude", "--help"}) {
		t.Errorf("none help argv = %q", got)
	}
}

func TestCheckSkipsOtherEngines(t *testing.T) {
	resetHelpCache(t)
	e := Resolve([]config.Engine{{Name: "ollama", Command: []string{"ollama", "run", "--bare"}}})[1]
	f := &fakeExec{}
	if err := e.Check(t.Context(), f.run); err != nil || len(f.recorded()) != 0 {
		t.Errorf("Check = %v, calls %+v; want nil and no calls", err, f.recorded())
	}
}
