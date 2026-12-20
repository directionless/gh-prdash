package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/directionless/gh-prdash/pkg/config"
)

const interactiveClaudeHelp = `Usage: claude [options] [prompt]
  --permission-mode <mode>   permission mode
  --restricted               restricted mode
  --strict-mcp-config        only --mcp-config servers
`

const interactiveCodexHelp = `Usage: codex [OPTIONS] [PROMPT]
  -m, --model <MODEL>
      --dangerously-bypass-approvals-and-sandbox
`

func interactiveEngines() (claude, codex Engine) {
	es := Resolve([]config.Engine{{Name: "codex"}})
	return es[0], es[1]
}

func TestInteractiveModel(t *testing.T) {
	claude, codex := interactiveEngines()
	withModel := func(e Engine, m string) Engine { e.Model = m; return e }
	tests := []struct {
		name string
		e    Engine
		flag string
		want string
	}{
		{"flag wins", withModel(claude, "opus"), "sonnet", "sonnet"},
		{"engine model", withModel(claude, "haiku"), "", "haiku"},
		{"claude default", claude, "", "opus"},
		{"codex default", codex, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.e.InteractiveModel(tt.flag); got != tt.want {
				t.Errorf("InteractiveModel(%q) = %q, want %q", tt.flag, got, tt.want)
			}
		})
	}
}

func TestInteractiveHarness(t *testing.T) {
	claude, codex := interactiveEngines()
	if got, want := claude.interactiveHarness("opus", "hi"), []string{"claude", "--restricted", "--strict-mcp-config", "--model", "opus", "--permission-mode", "bypassPermissions", "hi"}; !slices.Equal(got, want) {
		t.Errorf("claude harness = %q, want %q", got, want)
	}
	if got, want := codex.interactiveHarness("", "hi"), []string{"codex", "--dangerously-bypass-approvals-and-sandbox", "hi"}; !slices.Equal(got, want) {
		t.Errorf("codex harness = %q, want %q", got, want)
	}
	if got, want := codex.interactiveHarness("o3", "hi"), []string{"codex", "--model", "o3", "--dangerously-bypass-approvals-and-sandbox", "hi"}; !slices.Equal(got, want) {
		t.Errorf("codex harness with model = %q, want %q", got, want)
	}
}

func TestCheckInteractiveArgv(t *testing.T) {
	claude, codex := interactiveEngines()
	cArgv := claude.interactiveHarness("opus", "hi")
	xArgv := codex.interactiveHarness("", "hi")
	noSandbox := claude
	noSandbox.Sandbox = SandboxNone
	custom := Engine{Name: "x", Sandbox: SandboxContainer, Command: []string{"mytool"}}

	tests := []struct {
		name string
		e    Engine
		argv []string
		want string // substring of the error; "" means ok
	}{
		{"claude ok", claude, cArgv, ""},
		{"codex ok", codex, xArgv, ""},
		{"codex ok with -m", codex, []string{"codex", "-m", "o3", "--dangerously-bypass-approvals-and-sandbox", "hi"}, ""},
		{"claude ok with = forms", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model=opus", "--permission-mode=bypassPermissions", "hi"}, ""},
		{"claude without --restricted", claude, slices.DeleteFunc(slices.Clone(cArgv), func(a string) bool { return a == "--restricted" }), "--restricted"},
		{"claude without --strict-mcp-config", claude, slices.DeleteFunc(slices.Clone(cArgv), func(a string) bool { return a == "--strict-mcp-config" }), "--strict-mcp-config"},
		{"claude with -p", claude, []string{"claude", "-p", "--restricted", "--strict-mcp-config", "--permission-mode", "bypassPermissions", "hi"}, "-p"},
		{"claude with --tools Bash", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "bypassPermissions", "--tools", "Bash", "hi"}, "--tools"},
		{"claude with dontAsk", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "dontAsk", "hi"}, "bypassPermissions"},
		{"claude with = dontAsk", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode=dontAsk", "hi"}, "bypassPermissions"},
		{"claude without permission mode", claude, []string{"claude", "--restricted", "--strict-mcp-config", "hi"}, "--permission-mode"},
		{"prompt starting with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "bypassPermissions", "-hi"}, "-hi"},
		{"prompt after --", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "bypassPermissions", "--", "hi"}, "--"},
		{"two positionals", claude, append(slices.Clone(cArgv), "more"), "positional"},
		{"no positional", claude, cArgv[:len(cArgv)-1], "no prompt"},
		{"positional not last", claude, []string{"claude", "--restricted", "hi", "--strict-mcp-config", "--permission-mode", "bypassPermissions"}, "last"},
		{"model value starts with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model", "--tools", "--permission-mode", "bypassPermissions", "hi"}, "--model"},
		{"model = value starts with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model=-x", "--permission-mode", "bypassPermissions", "hi"}, "--model"},
		{"codex model value starts with -", codex, []string{"codex", "--model", "-x", "--dangerously-bypass-approvals-and-sandbox", "hi"}, "--model"},
		{"codex with exec", codex, []string{"codex", "exec", "--dangerously-bypass-approvals-and-sandbox", "hi"}, "positional"},
		{"codex with ignore-user-config", codex, []string{"codex", "--ignore-user-config", "--dangerously-bypass-approvals-and-sandbox", "hi"}, "--ignore-user-config"},
		{"codex with --sandbox", codex, []string{"codex", "--sandbox", "read-only", "--dangerously-bypass-approvals-and-sandbox", "hi"}, "--sandbox"},
		{"codex without bypass flag", codex, []string{"codex", "hi"}, "--dangerously-bypass-approvals-and-sandbox"},
		{"codex with claude's flag", codex, []string{"codex", "--restricted", "--dangerously-bypass-approvals-and-sandbox", "hi"}, "--restricted"},
		{"sandbox none, claude", noSandbox, cArgv, "sandbox"},
		{"custom engine", custom, []string{"mytool", "hi"}, "claude or codex"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.e.checkInteractiveArgv(tt.argv)
			switch {
			case tt.want == "" && err != nil:
				t.Errorf("unexpected error: %v", err)
			case tt.want != "" && err == nil:
				t.Errorf("argv %q passed, want an error naming %q", tt.argv, tt.want)
			case tt.want != "" && !strings.Contains(err.Error(), tt.want):
				t.Errorf("error %q doesn't name %q", err, tt.want)
			}
		})
	}

	noSandboxCodex := codex
	noSandboxCodex.Sandbox = SandboxNone
	if err := noSandboxCodex.checkInteractiveArgv(xArgv); err == nil {
		t.Error("codex argv passed with sandbox none")
	}
}

func TestCheckInteractiveRefusesCustomEngines(t *testing.T) {
	claude, codex := interactiveEngines()
	custom := Engine{Name: "x", Sandbox: SandboxContainer, Runtime: "container", Image: "img", Command: []string{"claude"}}
	hostClaude := claude
	hostClaude.Sandbox = SandboxNone
	badImage := claude
	badImage.Image = "-v"
	badRuntime := claude
	badRuntime.Runtime = "-x"

	for name, e := range map[string]Engine{"custom engine": custom, "sandbox none": hostClaude, "image starting with -": badImage, "runtime starting with -": badRuntime} {
		t.Run(name, func(t *testing.T) {
			resetHelpCache(t)
			if err := e.CheckInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run); err == nil {
				t.Error("CheckInteractive passed, want an error")
			}
		})
	}

	t.Run("claude ok", func(t *testing.T) {
		resetHelpCache(t)
		if err := claude.CheckInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	t.Run("claude help too old", func(t *testing.T) {
		resetHelpCache(t)
		old := strings.ReplaceAll(interactiveClaudeHelp, "--restricted", "")
		err := claude.CheckInteractive(t.Context(), (&fakeExec{help: old}).run)
		if err == nil || !strings.Contains(err.Error(), "--restricted") {
			t.Errorf("error = %v, want one naming --restricted", err)
		}
	})
	t.Run("codex ok", func(t *testing.T) {
		resetHelpCache(t)
		if err := codex.CheckInteractive(t.Context(), (&fakeExec{help: interactiveCodexHelp}).run); err != nil {
			t.Errorf("unexpected error: %v", err)
		}
	})
	t.Run("codex help too old", func(t *testing.T) {
		resetHelpCache(t)
		old := strings.ReplaceAll(interactiveCodexHelp, "--dangerously-bypass-approvals-and-sandbox", "")
		err := codex.CheckInteractive(t.Context(), (&fakeExec{help: old}).run)
		if err == nil || !strings.Contains(err.Error(), "--dangerously-bypass") {
			t.Errorf("error = %v, want one naming the bypass flag", err)
		}
	})
}
