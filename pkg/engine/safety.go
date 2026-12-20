package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/directionless/gh-prdash/pkg/persona"
)

// requiredHelpFlags must all appear in `claude --help`; an older Claude Code
// without them is refused.
var requiredHelpFlags = []string{"--restricted", "--tools", "--strict-mcp-config", "--permission-prompts"}

// The flags a claude engine may use; anything else in its argv is refused.
// Valued flags take the next element or an = form. --tools is variadic and
// handled on its own.
var (
	boolFlags = map[string]bool{
		"-p": true, "--print": true, "--restricted": true, "--strict-mcp-config": true, "--no-session-persistence": true,
	}
	valuedFlags = map[string]bool{
		"--permission-prompts": true, "--permission-mode": true, "--output-format": true, "--model": true,
		"--effort": true, "--append-system-prompt": true, "--fallback-model": true,
	}
	// requiredFlags must be in a claude engine's argv.
	requiredFlags = []string{"--restricted", "--strict-mcp-config"}
)

// allowedTools are the only tools a claude engine may name.
var allowedTools = map[string]bool{"Read": true, "Grep": true, "Glob": true, "Bash": true}

// helpOK caches successful --help checks per process, keyed by
// runtime, image and command; failures are not cached.
var helpOK sync.Map

// Check is the safety check. For every engine in a container, runtime and
// image must not look like flags. For claude and codex engines (other
// engines' argv is trusted as written) it checks both contexts' argv against
// an allowlist, then (once per process per runtime, image and command) that
// the CLI's help lists the flags prdash relies on. An engine named claude
// must run claude, and one named codex must run codex. The error says which rule failed.
func (e Engine) Check(ctx context.Context, run Exec) error {
	if e.Sandbox == SandboxContainer {
		if e.Runtime == "" || strings.HasPrefix(e.Runtime, "-") {
			return fmt.Errorf("engine %q: runtime %q must not be empty or start with -", e.Name, e.Runtime)
		}
		if e.Image == "" || strings.HasPrefix(e.Image, "-") {
			return fmt.Errorf("engine %q: image %q must not be empty or start with -", e.Name, e.Image)
		}
	}
	if e.Name == builtinName && !e.IsClaude() || e.Name == codexName && !e.IsCodex() {
		return fmt.Errorf("engine %q: an engine named %s must run %s, not %q", e.Name, e.Name, e.Name, e.Command)
	}
	var check func([]string) error
	var help helpCheck
	switch {
	case e.IsClaude():
		check, help = e.checkArgv, claudeHelp
	case e.IsCodex():
		check, help = e.checkCodexArgv, codexHelp
	default:
		return nil
	}
	for _, c := range []persona.Context{persona.ContextDiff, persona.ContextRepo} {
		if err := check(e.inner(c)); err != nil {
			return fmt.Errorf("engine %q: %s context: %w", e.Name, c, err)
		}
	}
	if err := e.checkHelp(ctx, run, help); err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	return nil
}

// Codex flags a codex engine may use after "exec"; anything else in its
// argv is refused. The only argument allowed is a final "-" (the prompt on
// stdin).
var (
	codexBoolFlags = map[string]bool{
		"--ephemeral": true, "--ignore-user-config": true, "--ignore-rules": true, "--skip-git-repo-check": true,
		"--dangerously-bypass-approvals-and-sandbox": true,
	}
	codexValuedFlags = map[string]bool{"--model": true, "-m": true, "--sandbox": true, "-s": true, "--color": true}
	// codexRequiredFlags must be in a codex engine's argv: no saved session
	// and none of the user's rules. --ignore-user-config is required on the
	// host and refused in a container (see checkCodexArgv).
	codexRequiredFlags = []string{"--ephemeral", "--ignore-rules"}
)

// checkCodexArgv checks a codex argv (argv[0] is the command): "exec" first,
// only allowlisted flags, a final "-" and no other argument, the required
// flags, and, outside a container, commands sandboxed read-only and
// codex's sandbox never bypassed.
func (e Engine) checkCodexArgv(argv []string) error {
	if len(argv) < 3 || argv[1] != "exec" || argv[len(argv)-1] != "-" {
		return errors.New(`a codex engine must run "codex exec ... -" (the prompt on stdin)`)
	}
	seen := map[string]bool{}
	var sandboxes []string
	args := argv[2 : len(argv)-1]
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasEq := strings.Cut(a, "=")
		switch {
		case !strings.HasPrefix(a, "-") || a == "-" || a == "--":
			return fmt.Errorf("argv contains the argument %q, which is not allowed for a codex engine", a)
		case codexBoolFlags[a]:
			seen[a] = true
		case codexValuedFlags[name]:
			if !hasEq {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return fmt.Errorf("%s needs a value that doesn't start with -", name)
				}
				i++
				val = args[i]
			}
			if name == "--sandbox" || name == "-s" {
				sandboxes = append(sandboxes, val)
			}
		default:
			return fmt.Errorf("argv contains %s, which is not allowed for a codex engine", a)
		}
	}
	for _, f := range codexRequiredFlags {
		if !seen[f] {
			return fmt.Errorf("argv lacks %s, which a codex engine must use", f)
		}
	}
	if e.Sandbox == SandboxContainer {
		if seen["--ignore-user-config"] {
			return errors.New("--ignore-user-config in a container would skip the config prdash writes there (which turns off analytics and plugins, and points codex at the token proxy)")
		}
		return nil
	}
	if !seen["--ignore-user-config"] {
		return fmt.Errorf("with sandbox %q a codex engine must use --ignore-user-config", e.Sandbox)
	}
	if seen["--dangerously-bypass-approvals-and-sandbox"] {
		return fmt.Errorf("--dangerously-bypass-approvals-and-sandbox with sandbox %q; it is only allowed in a container", e.Sandbox)
	}
	if len(sandboxes) == 0 {
		return fmt.Errorf("with sandbox %q a codex engine must use --sandbox read-only", e.Sandbox)
	}
	for _, s := range sandboxes {
		if s != "read-only" {
			return fmt.Errorf("--sandbox %s with sandbox %q; only read-only is allowed outside a container", s, e.Sandbox)
		}
	}
	return nil
}

// checkArgv checks a claude argv (argv[0] is the command): only allowlisted
// flags, no positional arguments and no "--" (either would turn what follows
// into prompt text), tools only from allowedTools and Bash only in a
// container, --permission-mode only dontAsk, and --restricted,
// --strict-mcp-config, --permission-prompts none and --tools all present.
func (e Engine) checkArgv(argv []string) error {
	var tools []string
	seen := map[string]bool{}
	values := map[string][]string{}
	args := argv[1:]
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, val, hasEq := strings.Cut(a, "=")
		switch {
		case a == "--":
			return errors.New(`argv contains "--", which is not allowed for a claude engine`)
		case !strings.HasPrefix(a, "-"):
			return fmt.Errorf("argv contains the argument %q, which is not allowed for a claude engine", a)
		case boolFlags[a]:
			seen[a] = true
		case name == "--tools":
			seen[name] = true
			if hasEq {
				tools = append(tools, splitTools(val)...)
			}
			// Variadic: every following element up to the next flag.
			for i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				tools = append(tools, splitTools(args[i])...)
			}
		case valuedFlags[name]:
			if !hasEq {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
					return fmt.Errorf("%s needs a value that doesn't start with -", name)
				}
				i++
				val = args[i]
			}
			seen[name] = true
			values[name] = append(values[name], val)
		default:
			return fmt.Errorf("argv contains %s, which is not allowed for a claude engine", a)
		}
	}

	for _, t := range tools {
		if !allowedTools[t] {
			return fmt.Errorf("--tools names %q; only Read, Grep, Glob and Bash are allowed", t)
		}
		if t == "Bash" && e.Sandbox != SandboxContainer {
			return fmt.Errorf("--tools names Bash with sandbox %q; Bash is only allowed in a container", e.Sandbox)
		}
	}
	for _, v := range values["--permission-mode"] {
		if v != "dontAsk" {
			return fmt.Errorf("--permission-mode must be dontAsk, not %q", v)
		}
	}
	for _, v := range values["--permission-prompts"] {
		if v != "none" {
			return fmt.Errorf("--permission-prompts must be none, not %q", v)
		}
	}
	for _, f := range append(requiredFlags, "--permission-prompts") {
		if !seen[f] {
			return fmt.Errorf("argv lacks %s, which a claude engine must use", f)
		}
	}
	if !seen["--tools"] {
		return errors.New("argv has no --tools: a claude engine must name its tools (--tools \"\" for none)")
	}
	return nil
}

// splitTools splits one --tools element on commas and spaces; "" names none.
func splitTools(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// helpCheck is how to confirm an engine's CLI supports the flags prdash
// relies on: the arguments after the command that print help, the flags
// it must list, and what to say when it doesn't.
type helpCheck struct {
	args     []string
	required []string
	tooOld   string
}

var (
	claudeHelp = helpCheck{[]string{"--help"}, requiredHelpFlags, "Claude Code is too old (update it, or rebuild the engine image)"}
	codexHelp  = helpCheck{
		[]string{"exec", "--help"},
		[]string{"--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check", "--dangerously-bypass-approvals-and-sandbox"},
		"codex is too old (update it, or rebuild the engine image)",
	}
)

// The interactive session runs the bare CLI, so its help check lists the
// top-level flags it uses.
var (
	claudeInteractiveHelp = helpCheck{
		[]string{"--help"},
		[]string{"--restricted", "--strict-mcp-config", "--permission-mode", "--tools"},
		"Claude Code is too old (update it, or rebuild the engine image)",
	}
	codexInteractiveHelp = helpCheck{
		[]string{"--help"},
		[]string{"--dangerously-bypass-approvals-and-sandbox", "--model"},
		"codex is too old (update it, or rebuild the engine image)",
	}
)

func (e Engine) checkHelp(ctx context.Context, run Exec, h helpCheck) error {
	var argv, env []string
	cmd := append([]string{e.Command[0]}, h.args...)
	key := "\x00\x00" + strings.Join(cmd, " ")
	if e.Sandbox == SandboxContainer {
		name, err := containerName()
		if err != nil {
			return err
		}
		argv = append(append(e.containerPrefix(name), e.Image), cmd...)
		env = baseEnv(os.Getenv)
		key = e.Runtime + "\x00" + e.Image + "\x00" + strings.Join(cmd, " ")
	} else {
		argv = cmd
	}
	if _, ok := helpOK.Load(key); ok {
		return nil
	}
	out, err := run(ctx, argv, "", env, "")
	if err != nil {
		return fmt.Errorf("safety check: %s: %w", strings.Join(argv, " "), err)
	}
	for _, f := range h.required {
		if !strings.Contains(out, f) {
			return fmt.Errorf("safety check: `%s` doesn't list %s; %s", strings.Join(cmd, " "), f, h.tooOld)
		}
	}
	helpOK.Store(key, true)
	return nil
}
