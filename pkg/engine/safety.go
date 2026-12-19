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
// image must not look like flags. For claude engines (other engines' argv is
// trusted as written) it checks both contexts' argv against an allowlist,
// then (once per process per runtime, image and command) that
// `claude --help` lists the flags the built-in relies on. An engine named
// claude must run claude. The error says which rule failed.
func (e Engine) Check(ctx context.Context, run Exec) error {
	if e.Sandbox == SandboxContainer {
		if e.Runtime == "" || strings.HasPrefix(e.Runtime, "-") {
			return fmt.Errorf("engine %q: runtime %q must not be empty or start with -", e.Name, e.Runtime)
		}
		if e.Image == "" || strings.HasPrefix(e.Image, "-") {
			return fmt.Errorf("engine %q: image %q must not be empty or start with -", e.Name, e.Image)
		}
	}
	if !e.IsClaude() {
		if e.Name == builtinName {
			return fmt.Errorf("engine %q: an engine named claude must run claude, not %q", e.Name, e.Command)
		}
		return nil
	}
	for _, c := range []persona.Context{persona.ContextDiff, persona.ContextRepo} {
		if err := e.checkArgv(e.inner(c)); err != nil {
			return fmt.Errorf("engine %q: %s context: %w", e.Name, c, err)
		}
	}
	if err := e.checkHelp(ctx, run); err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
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

func (e Engine) checkHelp(ctx context.Context, run Exec) error {
	var argv, env []string
	key := "\x00\x00" + e.Command[0]
	if e.Sandbox == SandboxContainer {
		name, err := containerName()
		if err != nil {
			return err
		}
		argv = append(e.containerPrefix(name), e.Image, e.Command[0], "--help")
		env = baseEnv(os.Getenv)
		key = e.Runtime + "\x00" + e.Image + "\x00" + e.Command[0]
	} else {
		argv = []string{e.Command[0], "--help"}
	}
	if _, ok := helpOK.Load(key); ok {
		return nil
	}
	out, err := run(ctx, argv, "", env, "")
	if err != nil {
		return fmt.Errorf("safety check: %s: %w", strings.Join(argv, " "), err)
	}
	for _, f := range requiredHelpFlags {
		if !strings.Contains(out, f) {
			return fmt.Errorf("safety check: `%s --help` doesn't list %s; Claude Code is too old (update it, or rebuild the engine image)", e.Command[0], f)
		}
	}
	helpOK.Store(key, true)
	return nil
}
