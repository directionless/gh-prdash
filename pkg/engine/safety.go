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

// forbiddenFlags are refused anywhere in a claude engine's argv. The
// allowed/disallowed tools flags carry permission rules that could widen what
// --tools grants, and the check can't reason about them.
var forbiddenFlags = []string{
	"--bare", "--dangerously-skip-permissions", "--allow-dangerously-skip-permissions",
	"--allowedTools", "--allowed-tools", "--disallowedTools", "--disallowed-tools",
}

// allowedTools are the only tools a claude engine may name.
var allowedTools = map[string]bool{"Read": true, "Grep": true, "Glob": true, "Bash": true}

// helpOK caches successful --help checks per process, keyed by
// runtime, image and command; failures are not cached.
var helpOK sync.Map

// Check is the safety check for claude engines; other engines' argv is
// trusted as written. It checks both contexts' argv, then (once per process
// per runtime, image and command) that `claude --help` lists the flags the
// built-in relies on. The error says which rule failed.
func (e Engine) Check(ctx context.Context, run Exec) error {
	if !e.IsClaude() {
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

func (e Engine) checkArgv(argv []string) error {
	for _, a := range argv {
		for _, f := range forbiddenFlags {
			if a == f || strings.HasPrefix(a, f+"=") {
				return fmt.Errorf("argv contains %s, which is never allowed", f)
			}
		}
		if strings.Contains(a, "bypassPermissions") {
			return errors.New("argv contains bypassPermissions, which is never allowed")
		}
	}
	tools, ok := toolsNamed(argv)
	if !ok {
		return errors.New("argv has no --tools: a claude engine must name its tools (--tools \"\" for none)")
	}
	for _, t := range tools {
		if !allowedTools[t] {
			return fmt.Errorf("--tools names %q; only Read, Grep, Glob and Bash are allowed", t)
		}
		if t == "Bash" && e.Sandbox != SandboxContainer {
			return fmt.Errorf("--tools names Bash with sandbox %q; Bash is only allowed in a container", e.Sandbox)
		}
	}
	return nil
}

// toolsNamed returns every tool that argv's --tools options name, and
// whether argv has a --tools option at all. --tools is variadic: its value is
// every following element up to the next flag, and each element may list
// several tools split by commas or spaces. An empty value names no tools.
func toolsNamed(argv []string) (tools []string, present bool) {
	split := func(s string) {
		tools = append(tools, strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })...)
	}
	inTools := false
	for _, a := range argv {
		switch {
		case a == "--tools":
			inTools, present = true, true
		case strings.HasPrefix(a, "--tools="):
			inTools, present = true, true
			split(strings.TrimPrefix(a, "--tools="))
		case strings.HasPrefix(a, "-"):
			inTools = false
		case inTools:
			split(a)
		}
	}
	return tools, present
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
		env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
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
