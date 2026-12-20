package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// defaultInteractiveModel is the claude model for an interactive session when
// neither -model nor the engine names one.
const defaultInteractiveModel = "opus"

// InteractiveModel is the model for an interactive session: flag, else the
// engine's model, else opus for claude and none (the CLI's default) for codex.
func (e Engine) InteractiveModel(flag string) string {
	switch {
	case flag != "":
		return flag
	case e.Model != "":
		return e.Model
	case e.IsClaude():
		return defaultInteractiveModel
	}
	return ""
}

// interactiveHarness is the command run in the container for an interactive
// session: the CLI without -p or exec, permissions bypassed (the container is
// the sandbox), and prompt as its one positional argument. It is checked by
// checkInteractiveArgv before use.
func (e Engine) interactiveHarness(model, prompt string) []string {
	if e.IsCodex() {
		argv := []string{e.Command[0]}
		if model != "" {
			argv = append(argv, "--model", model)
		}
		return append(argv, "--dangerously-bypass-approvals-and-sandbox", prompt)
	}
	argv := []string{e.Command[0], "--restricted", "--strict-mcp-config"}
	if model != "" {
		argv = append(argv, "--model", model)
	}
	return append(argv, "--permission-mode", "bypassPermissions", prompt)
}

var (
	claudeInteractiveBool   = map[string]bool{"--restricted": true, "--strict-mcp-config": true}
	claudeInteractiveValued = map[string]bool{"--model": true, "--permission-mode": true}
	codexInteractiveBool    = map[string]bool{"--dangerously-bypass-approvals-and-sandbox": true}
	codexInteractiveValued  = map[string]bool{"--model": true, "-m": true}
	// claudeInteractiveRequired must be in a claude interactive argv.
	claudeInteractiveRequired = []string{"--restricted", "--strict-mcp-config"}
)

// checkInteractiveArgv checks an interactive argv (argv[0] is the command)
// against its own allowlists: only the flags listed above, --permission-mode
// only bypassPermissions, exactly one positional (the prompt), last and not
// starting with -, and for claude both required flags. Interactive sessions
// run only in a container, which is what makes the bypass flags safe.
func (e Engine) checkInteractiveArgv(argv []string) error {
	if e.Sandbox != SandboxContainer {
		return fmt.Errorf("an interactive session needs sandbox %q, not %q", SandboxContainer, e.Sandbox)
	}
	var bools, valued map[string]bool
	kind := "claude"
	switch {
	case e.IsClaude():
		bools, valued = claudeInteractiveBool, claudeInteractiveValued
	case e.IsCodex():
		bools, valued, kind = codexInteractiveBool, codexInteractiveValued, "codex"
	default:
		return errors.New("an interactive session needs a claude or codex engine")
	}
	if len(argv) < 2 {
		return fmt.Errorf("argv has no prompt: a %s interactive session needs exactly one", kind)
	}
	seen := map[string]bool{}
	var positionals []string
	positionalAt := -1
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasEq := strings.Cut(a, "=")
		switch {
		case a == "--":
			return fmt.Errorf(`argv contains "--", which is not allowed for an interactive %s session`, kind)
		case !strings.HasPrefix(a, "-"):
			positionals = append(positionals, a)
			positionalAt = i
		case bools[a]:
			seen[a] = true
		case valued[name]:
			if !hasEq {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return fmt.Errorf("%s needs a value that doesn't start with -", name)
				}
				i++
				val = args[i]
			}
			if val == "" || strings.HasPrefix(val, "-") {
				return fmt.Errorf("%s needs a value that doesn't start with -", name)
			}
			if name == "--permission-mode" && val != "bypassPermissions" {
				return fmt.Errorf("--permission-mode must be bypassPermissions, not %q", val)
			}
			seen[name] = true
		default:
			return fmt.Errorf("argv contains %s, which is not allowed for an interactive %s session", a, kind)
		}
	}
	switch {
	case len(positionals) == 0:
		return fmt.Errorf("argv has no prompt: a %s interactive session needs exactly one", kind)
	case len(positionals) > 1:
		return fmt.Errorf("argv has %d positional arguments (%q ...); an interactive %s session takes only the prompt", len(positionals), positionals[0], kind)
	case positionalAt != len(args)-1:
		return errors.New("the prompt must be the last argument")
	}
	if kind == "claude" {
		for _, f := range claudeInteractiveRequired {
			if !seen[f] {
				return fmt.Errorf("argv lacks %s, which a claude engine must use", f)
			}
		}
		if !seen["--permission-mode"] {
			return errors.New("argv lacks --permission-mode bypassPermissions")
		}
	} else if !seen["--dangerously-bypass-approvals-and-sandbox"] {
		return errors.New("argv lacks --dangerously-bypass-approvals-and-sandbox")
	}
	return nil
}

// CheckInteractive is the safety check for an interactive session: the engine
// must be the built-in claude or codex in a container, runtime and image must
// not look like flags, and (once per process) the CLI's help must list the
// flags the session relies on.
func (e Engine) CheckInteractive(ctx context.Context, run Exec) error {
	if !e.Builtin {
		return fmt.Errorf("engine %q: an interactive session needs the built-in claude or codex engine", e.Name)
	}
	if e.Sandbox != SandboxContainer {
		return fmt.Errorf("engine %q: an interactive session needs sandbox %q, not %q", e.Name, SandboxContainer, e.Sandbox)
	}
	if e.Runtime == "" || strings.HasPrefix(e.Runtime, "-") {
		return fmt.Errorf("engine %q: runtime %q must not be empty or start with -", e.Name, e.Runtime)
	}
	if e.Image == "" || strings.HasPrefix(e.Image, "-") {
		return fmt.Errorf("engine %q: image %q must not be empty or start with -", e.Name, e.Image)
	}
	var help helpCheck
	switch {
	case e.IsClaude():
		help = claudeInteractiveHelp
	case e.IsCodex():
		help = codexInteractiveHelp
	default:
		return fmt.Errorf("engine %q: an interactive session needs claude or codex, not %q", e.Name, e.Command[0])
	}
	if err := e.checkHelp(ctx, run, help); err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	return nil
}
