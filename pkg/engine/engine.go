// Package engine runs review engines: the built-in claude engine, the
// built-in codex engine when configured, and any other configured ones, in a container sandbox or directly on the host.
package engine

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/persona"
)

// Sandbox modes.
const (
	SandboxContainer = "container"
	SandboxNone      = "none"
)

const (
	defaultRuntime = "container"
	defaultImage   = "prdash-engine:latest"
	builtinName    = "claude"
	// tokenVar is the one variable passed into a claude container.
	tokenVar = "CLAUDE_CODE_OAUTH_TOKEN" //nolint:gosec // the variable's name, not a credential
)

// builtinCommand is the built-in claude engine's command. Its tool args are
// derived from the sandbox mode (see toolArgs). Never --bare.
var builtinCommand = []string{
	"claude", "-p", "--restricted", "--strict-mcp-config", "--permission-prompts", "none",
	"--permission-mode", "dontAsk", "--no-session-persistence", "--output-format", "text",
}

// Engine is a resolved engine: config merged with defaults and the built-in.
type Engine struct {
	Name, Model, Sandbox, Runtime, Image string
	Command, DiffArgs, RepoArgs          []string
	Builtin                              bool // a built-in command (claude or codex): prdash adds model, tool or sandbox args
	Jobs                                 int  // reviews run at once, at least 1
	Off                                  bool // "jobs": 0: not used unless picked with -engine
}

// Resolve returns the built-in claude engine first, overridden by a config
// entry named "claude", then the other configured engines in config order.
// An entry named "codex" with no command gets the built-in codex command.
func Resolve(cfg []config.Engine) []Engine {
	claude := Engine{
		Name:    builtinName,
		Sandbox: SandboxContainer,
		Runtime: defaultRuntime,
		Image:   defaultImage,
		Command: slices.Clone(builtinCommand),
		Builtin: true,
		Jobs:    1,
	}
	var others []Engine
	for _, c := range cfg {
		if c.Name != builtinName {
			e := Engine{
				Name: c.Name, Model: c.Model, Sandbox: c.Sandbox, Runtime: c.Runtime, Image: c.Image,
				Command:  slices.Clone(c.Command),
				DiffArgs: slices.Clone(c.DiffArgs),
				RepoArgs: slices.Clone(c.RepoArgs),
				Jobs:     c.Jobs,
				Off:      c.Off,
			}
			if c.Name == codexName && len(c.Command) == 0 {
				e.Command, e.Builtin = slices.Clone(builtinCodexCommand), true
			}
			others = append(others, withDefaults(e))
			continue
		}
		claude.Model = orDefault(c.Model, claude.Model)
		claude.Sandbox = orDefault(c.Sandbox, claude.Sandbox)
		claude.Runtime = orDefault(c.Runtime, claude.Runtime)
		claude.Image = orDefault(c.Image, claude.Image)
		claude.Jobs = max(c.Jobs, 1)
		claude.Off = c.Off
		if len(c.Command) > 0 {
			claude.Command = slices.Clone(c.Command)
		}
		claude.DiffArgs = slices.Clone(c.DiffArgs)
		claude.RepoArgs = slices.Clone(c.RepoArgs)
	}
	return append([]Engine{claude}, others...)
}

// orDefault returns v, or def when v is empty.
func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func withDefaults(e Engine) Engine {
	e.Sandbox = orDefault(e.Sandbox, SandboxContainer)
	e.Runtime = orDefault(e.Runtime, defaultRuntime)
	e.Image = orDefault(e.Image, defaultImage)
	e.Jobs = max(e.Jobs, 1)
	return e
}

// IsClaude reports whether the engine runs Claude Code, and so gets the
// safety check and the sign-in token.
func (e Engine) IsClaude() bool {
	// EqualFold: macOS file systems are case-insensitive, so Claude is claude.
	return len(e.Command) > 0 && strings.EqualFold(filepath.Base(e.Command[0]), "claude")
}

// inner is the engine's own command for ctx, without any container wrapping.
func (e Engine) inner(ctx persona.Context) []string {
	argv := slices.Clone(e.Command)
	codex := e.Builtin && e.IsCodex()
	switch {
	case codex:
		if e.Model != "" {
			argv = append(argv, "--model", e.Model)
		}
		argv = append(argv, e.codexSandboxArgs()...)
	case e.Builtin:
		if e.Model != "" {
			argv = append(argv, "--model", e.Model)
		}
		argv = append(argv, e.toolArgs(ctx)...)
	}
	if ctx == persona.ContextRepo {
		argv = append(argv, e.RepoArgs...)
	} else {
		argv = append(argv, e.DiffArgs...)
	}
	if codex {
		argv = append(argv, "-") // the prompt is on stdin
	}
	return argv
}

// toolArgs are the built-in's --tools args: Bash only inside a container.
func (e Engine) toolArgs(ctx persona.Context) []string {
	switch {
	case e.Sandbox == SandboxContainer:
		return []string{"--tools", "Read,Grep,Glob,Bash"}
	case ctx == persona.ContextRepo:
		return []string{"--tools", "Read,Grep,Glob"}
	default:
		return []string{"--tools", ""}
	}
}

// containerPrefix is `<runtime> run --rm -i --name <name>`.
func (e Engine) containerPrefix(name string) []string {
	return []string{e.Runtime, "run", "--rm", "-i", "--name", name}
}

// Argv is the full command line for ctx. In a container, workDir (repo
// context only) is mounted at /work; diff context mounts nothing. Tokens
// are passed by name only: their values are in the runtime's environment.
// A codex command runs behind codexSetup, which writes its sign-in and
// config files.
func (e Engine) Argv(ctx persona.Context, workDir, containerName string) []string {
	return e.launchArgv(ctx, workDir, containerName, launch{})
}

// launchArgv is Argv plus one run's launch extras.
func (e Engine) launchArgv(ctx persona.Context, workDir, containerName string, l launch) []string {
	if e.Sandbox != SandboxContainer {
		return e.inner(ctx)
	}
	argv := append(e.containerPrefix(containerName), e.signInEnvFlags(l)...)
	if ctx == persona.ContextRepo && workDir != "" {
		argv = append(argv, "-v", workDir+":/work", "-w", "/work")
	} else {
		argv = append(argv, "-w", "/tmp")
	}
	argv = append(argv, e.Image)
	if e.IsCodex() {
		argv = append(argv, "sh", "-c", codexSetup, "sh")
	}
	return append(argv, e.inner(ctx)...)
}

// signInEnvFlags are the -e flags that pass the sign-in into a container
// by name: the claude token or the codex files' variables, then the
// launch's own variables. Their values are in the runtime's environment.
func (e Engine) signInEnvFlags(l launch) []string {
	var flags []string
	if e.IsClaude() {
		flags = append(flags, "-e", tokenVar)
	}
	if e.IsCodex() {
		flags = append(flags, "-e", codexAuthVar, "-e", codexConfigVar)
	}
	for _, v := range l.vars {
		flags = append(flags, "-e", v)
	}
	return flags
}

// errNoToken says how to create the container sign-in token.
var errNoToken = errors.New(tokenVar + " is not set: a container can't reach Claude Code's keychain login. " +
	"Run `claude setup-token` once, store the token in 1Password, and add " + tokenVar + "=op://... to op.env")

// Env is the environment for the engine's process. In a container that is
// the runtime CLI, which gets PATH, HOME and (for claude) the sign-in token,
// nothing else; a codex container's sign-in is added by Run. With no sandbox it is nil: inherit the parent environment.
func (e Engine) Env(getenv func(string) string) ([]string, error) {
	if e.Sandbox != SandboxContainer {
		return nil, nil
	}
	env := baseEnv(getenv)
	if !e.IsClaude() {
		return env, nil
	}
	tok := getenv(tokenVar)
	if tok == "" {
		return nil, errNoToken
	}
	return append(env, tokenVar+"="+tok), nil
}

// baseEnv is what the runtime CLI gets when it needs no token: PATH and HOME.
func baseEnv(getenv func(string) string) []string {
	return []string{"PATH=" + getenv("PATH"), "HOME=" + getenv("HOME")}
}
