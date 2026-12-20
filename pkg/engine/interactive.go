package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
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
// session: the CLI without -p or exec, and prompt as its one positional
// argument. Codex runs with approvals and its own sandbox bypassed (the
// container is the sandbox). Claude keeps --restricted, which refuses
// bypassPermissions, so it runs in auto mode (a classifier approves routine
// commands and edits and asks the person at the terminal about the rest),
// with its tools named: restricted mode drops Bash unless --tools names it,
// and "default" doesn't count. It is checked by checkInteractiveArgv before
// use.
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
	// --restricted confines the file tools to the working directories, so
	// /prdash must be added to be readable.
	return append(argv, "--add-dir", "/prdash", "--tools", claudeInteractiveTools, "--permission-mode", "auto", prompt)
}

var (
	claudeInteractiveBool   = map[string]bool{"--restricted": true, "--strict-mcp-config": true}
	claudeInteractiveValued = map[string]bool{"--model": true, "--permission-mode": true, "--tools": true, "--add-dir": true}
	codexInteractiveBool    = map[string]bool{"--dangerously-bypass-approvals-and-sandbox": true}
	codexInteractiveValued  = map[string]bool{"--model": true, "-m": true}
	// claudeInteractiveRequired must be in a claude interactive argv.
	claudeInteractiveRequired = []string{"--restricted", "--strict-mcp-config"}
)

// checkInteractiveArgv checks an interactive argv (argv[0] is the command)
// against its own allowlists: only the flags listed above, --permission-mode
// only auto, --tools only claudeInteractiveTools, exactly one positional (the prompt), last and not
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
			if name == "--permission-mode" && val != "auto" {
				return fmt.Errorf("--permission-mode must be auto, not %q", val)
			}
			if name == "--add-dir" && val != "/prdash" {
				return fmt.Errorf("--add-dir must be /prdash, not %q", val)
			}
			if name == "--tools" && val != claudeInteractiveTools {
				return fmt.Errorf("--tools must be %s, not %q", claudeInteractiveTools, val)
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
			return errors.New("argv lacks --permission-mode auto")
		}
		if !seen["--tools"] {
			return errors.New("argv lacks --tools " + claudeInteractiveTools)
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

// interactiveMaxSession caps an interactive session's token proxy grants:
// they expire then even if the session goes on. The container isn't stopped.
const interactiveMaxSession = 2 * time.Hour

// The git identity for commits made in an interactive container, so the
// user's own isn't passed in.
const (
	interactiveGitName  = "prdash interactive"
	interactiveGitEmail = "interactive@prdash.invalid"
)

// interactiveGitVars are passed into the container by name; RunInteractive
// puts their values in the runtime's env.
var interactiveGitVars = []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"}

// Session is one interactive run.
type Session struct {
	Prompt             string
	Model              string // already resolved (InteractiveModel)
	Term               string // the terminal type for TERM, "" for none; set by RunInteractive
	WorkDir            string // throwaway clone → /work
	ContextDir         string // → /prdash:ro
	OutDir             string // → /out
	BaseStart, PRStart string // SHAs of <base> and pr when cloned
	// GitName and GitEmail are the identity commits in the container are
	// made with: the user's own, so the patches need no rewriting. Empty or
	// unusable values fall back to a placeholder identity.
	GitName, GitEmail string
	Broker            Broker

	caCert string // the broker's CA (PEM) when it serves HTTPS; set by RunInteractive
}

// caCertVar carries the token proxy's CA certificate into a codex container
// when the proxy serves HTTPS. It is public: only the proxy holds the key.
const caCertVar = "PRDASH_CA_CERT"

// caCertBroker is a Broker serving HTTPS, whose CA clients must trust.
type caCertBroker interface{ CACertPEM() []byte }

// interactiveStarted is the file interactiveWrap creates in the out dir
// just before it runs the harness. Its presence tells a harness that ran
// and exited non-zero from a container that failed to start. The container
// can forge or delete it, which only changes how that exit is reported.
const interactiveStarted = ".prdash-started"

// interactiveWrap runs in the container. Its arguments are the out dir, the
// base and pr starting SHAs, then the harness. When given codex's sign-in
// it writes the files (exiting 1 without running the harness if it can't)
// and unsets their variables. It marks the session started, runs the
// harness as a child (never exec, so the export still runs) with Ctrl-C
// caught so it doesn't kill the wrapper, then, ignoring Ctrl-C, exports the
// work to the out dir: uncommitted changes as uncommitted.diff, and each
// local branch's new commits (not on either starting SHA) as patches in a
// directory named after the branch, made safe as a single path component.
// The "--" after the revisions stops git refusing a branch named like a
// path in the tree as ambiguous. It exits with the harness's status.
// printf, not ':', creates the marker: a failed redirection on a special
// built-in would end the shell.
// claudeInteractiveState is the container's ~/.claude.json for a claude
// session: first-run setup done and /work and /prdash trusted, so claude opens straight
// on the seeded prompt instead of asking for a theme and folder trust.
const claudeInteractiveState = `{"hasCompletedOnboarding":true,"projects":{"/work":{"hasTrustDialogAccepted":true},"/prdash":{"hasTrustDialogAccepted":true}}}`

const interactiveWrap = `out="$1"; base="$2"; pr="$3"; shift 3
if [ -n "${` + codexAuthVar + `+x}" ]; then
  (` + codexWriteSignIn + `) || { echo 'prdash: could not write codex sign-in' >&2; exit 1; }
  ` + codexUnset + `
fi
if [ -n "${` + caCertVar + `+x}" ]; then
  { cat /etc/ssl/certs/ca-certificates.crt 2>/dev/null; printf '%s\n' "$` + caCertVar + `"; } > "$HOME/.prdash-ca.pem" \
    || { echo 'prdash: could not write the token proxy CA' >&2; exit 1; }
  export CODEX_CA_CERTIFICATE="$HOME/.prdash-ca.pem"
  unset ` + caCertVar + `
fi
if [ "$1" = claude ] && [ ! -e "$HOME/.claude.json" ]; then
  printf '%s' '` + claudeInteractiveState + `' > "$HOME/.claude.json"
fi
printf '' > "$out/` + interactiveStarted + `" 2>/dev/null
trap : INT
"$@"; st=$?
trap '' INT
git add -A && { git diff --cached --quiet || git diff --cached --binary > "$out/uncommitted.diff"; }
git for-each-ref --format='%(refname:short)' refs/heads/ | while read -r b; do
  [ "$(git rev-list --count "$b" --not "$base" "$pr" --)" -gt 0 ] || continue
  git format-patch -q -o "$out/$(printf %s "$b" | tr -c 'A-Za-z0-9._-' _)" "$b" --not "$base" "$pr" --
done
exit $st
`

// interactiveArgv is the container command line for an interactive
// session: the clone at /work, the context read-only at /prdash, the out
// dir at /out, variables by name only, and the harness behind
// interactiveWrap.
func (e Engine) interactiveArgv(s Session, name string, l launch) []string {
	argv := append([]string{e.Runtime, "run", "--rm", "-it", "--name", name}, e.signInEnvFlags(l)...)
	for _, v := range interactiveGitVars {
		argv = append(argv, "-e", v)
	}
	if s.Term != "" {
		argv = append(argv, "-e", "TERM")
	}
	if s.caCert != "" {
		argv = append(argv, "-e", caCertVar)
	}
	argv = append(argv,
		"-v", s.WorkDir+":/work", "-v", s.ContextDir+":/prdash:ro", "-v", s.OutDir+":/out",
		"-w", "/work", e.Image,
		"sh", "-c", interactiveWrap, "sh", "/out", s.BaseStart, s.PRStart)
	return append(argv, e.interactiveHarness(s.Model, s.Prompt)...)
}

// claudeInteractiveTools are the tools a claude session gets: enough to
// read, edit, run commands and commit.
const claudeInteractiveTools = "Bash,Read,Edit,Write,Grep,Glob"

// GitIdentity is the identity an interactive session commits with: name
// and email if both are usable (non-empty, at most 200 bytes, no control
// characters or angle brackets), else the placeholder.
func GitIdentity(name, email string) (string, string) {
	usable := func(v string) bool {
		return v != "" && len(v) <= 200 && !strings.ContainsAny(v, "<>") &&
			!strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f })
	}
	if usable(name) && usable(email) {
		return name, email
	}
	return interactiveGitName, interactiveGitEmail
}

// IsPlaceholderIdentity reports whether a session given name and email
// commits as the placeholder identity.
func IsPlaceholderIdentity(name, email string) bool {
	n, _ := GitIdentity(name, email)
	return n == interactiveGitName
}

var termRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.+_-]{0,63}$`)

var shaRE = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// checkSession refuses mount paths that aren't absolute or that hold a ':'
// (the runtime's mount separator), and starting points that aren't SHAs.
func checkSession(s Session) error {
	for name, dir := range map[string]string{"work": s.WorkDir, "context": s.ContextDir, "out": s.OutDir} {
		if !filepath.IsAbs(dir) || strings.Contains(dir, ":") {
			return fmt.Errorf("%s dir %q must be an absolute path without ':'", name, dir)
		}
	}
	for name, sha := range map[string]string{"base": s.BaseStart, "pr": s.PRStart} {
		if !shaRE.MatchString(sha) {
			return fmt.Errorf("%s start %q is not a commit SHA", name, sha)
		}
	}
	return nil
}

// RunInteractive runs an interactive session on the terminal and returns
// when the container exits. Grants last the session, up to
// interactiveMaxSession, and are revoked on return; the container itself
// runs until the harness exits or ctx ends. Token values are scrubbed from
// the error; the terminal output isn't captured, so it can't be.
// When the harness ran and the container then exited non-zero, the error
// is a *HarnessExitError.
func (e Engine) RunInteractive(ctx context.Context, run Exec, term TermExec, s Session) error {
	err := e.interactiveOnce(ctx, run, term, s)
	if err != nil {
		if msg := scrub(err.Error()); msg != err.Error() {
			// A fresh error: wrapping would keep the token reachable via Unwrap.
			var he *HarnessExitError
			if errors.As(err, &he) {
				return &HarnessExitError{Err: errors.New(msg)}
			}
			err = errors.New(msg)
		}
	}
	return err
}

// HarnessExitError is a session whose harness ran, then exited non-zero
// (or whose container ended abnormally after the harness started). The
// work, if any, was exported; it is not a failure to launch.
type HarnessExitError struct{ Err error }

func (e *HarnessExitError) Error() string { return e.Err.Error() }
func (e *HarnessExitError) Unwrap() error { return e.Err }

// harnessStarted reports whether interactiveWrap marked the session
// started in outDir. It only looks at the entry, never opens it.
func harnessStarted(outDir string) bool {
	fi, err := os.Lstat(filepath.Join(outDir, interactiveStarted))
	return err == nil && fi.Mode().IsRegular()
}

func (e Engine) interactiveOnce(ctx context.Context, run Exec, term TermExec, s Session) error {
	if err := e.CheckInteractive(ctx, run); err != nil {
		return err
	}
	if err := checkSession(s); err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	if err := e.checkInteractiveArgv(e.interactiveHarness(s.Model, s.Prompt)); err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	if e.IsCodex() && s.Broker != nil {
		// Codex's start-up workspace check refuses a ChatGPT backend that
		// isn't https, so an interactive codex session needs the proxy over
		// HTTPS, and the container must trust its CA. Checked before any
		// grant is made.
		c, ok := s.Broker.(caCertBroker)
		if !ok || len(c.CACertPEM()) == 0 {
			return fmt.Errorf("engine %q: an interactive codex session needs the token proxy over HTTPS", e.Name)
		}
		s.caCert = string(c.CACertPEM())
	}
	env, err := e.Env(os.Getenv)
	if err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	// Grants take their expiry from this context's deadline. Grant doesn't
	// keep the context, so cancelling it after setup revokes nothing.
	sctx, cancel := context.WithTimeout(ctx, interactiveMaxSession)
	env, l, revoke, err := e.containerSetup(sctx, run, s.Broker, env)
	cancel()
	if err != nil {
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	defer revoke()
	if e.IsCodex() {
		brokerURL := ""
		if s.Broker != nil {
			brokerURL = s.Broker.URL()
		}
		for i, kv := range env {
			if strings.HasPrefix(kv, codexConfigVar+"=") {
				env[i] = codexConfigVar + "=" + codexInteractiveConfig(brokerURL)
			}
		}
	}
	name, err := containerName()
	if err != nil {
		return err
	}
	// The harnesses draw full-screen UIs, which need the terminal type. It
	// isn't secret, but it comes from the host, so only a plain name passes.
	s.Term = os.Getenv("TERM")
	if !termRE.MatchString(s.Term) {
		s.Term = ""
	}
	argv := e.interactiveArgv(s, name, l)
	gitName, gitEmail := GitIdentity(s.GitName, s.GitEmail)
	env = append(env,
		"GIT_AUTHOR_NAME="+gitName, "GIT_AUTHOR_EMAIL="+gitEmail,
		"GIT_COMMITTER_NAME="+gitName, "GIT_COMMITTER_EMAIL="+gitEmail)
	if s.Term != "" {
		env = append(env, "TERM="+s.Term)
	}
	if s.caCert != "" {
		env = append(env, caCertVar+"="+s.caCert)
	}
	if err := term(ctx, argv, env); err != nil {
		if ctx.Err() != nil {
			e.stop(ctx, run, name)
			return fmt.Errorf("engine %q: %w", e.Name, ctx.Err())
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) && harnessStarted(s.OutDir) {
			return &HarnessExitError{Err: fmt.Errorf("engine %q: the session ended with %w", e.Name, err)}
		}
		return fmt.Errorf("engine %q: %w", e.Name, err)
	}
	return nil
}
