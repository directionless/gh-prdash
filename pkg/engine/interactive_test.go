package engine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/config"
)

const interactiveClaudeHelp = `Usage: claude [options] [prompt]
  --permission-mode <mode>   permission mode
  --restricted               restricted mode
  --strict-mcp-config        only --mcp-config servers
  --tools <tools...>         built-in tools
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
	if got, want := claude.interactiveHarness("opus", "hi"), []string{"claude", "--restricted", "--strict-mcp-config", "--model", "opus", "--add-dir", "/prdash", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}; !slices.Equal(got, want) {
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
		{"claude ok with = forms", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model=opus", "--tools=" + claudeInteractiveTools, "--permission-mode=auto", "hi"}, ""},
		{"claude without --restricted", claude, slices.DeleteFunc(slices.Clone(cArgv), func(a string) bool { return a == "--restricted" }), "--restricted"},
		{"claude without --strict-mcp-config", claude, slices.DeleteFunc(slices.Clone(cArgv), func(a string) bool { return a == "--strict-mcp-config" }), "--strict-mcp-config"},
		{"claude with -p", claude, []string{"claude", "-p", "--restricted", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}, "-p"},
		{"claude with --tools Bash", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "--tools", "Bash", "hi"}, "--tools"},
		{"claude with dontAsk", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "dontAsk", "hi"}, "must be auto"},
		{"claude with = dontAsk", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode=dontAsk", "hi"}, "must be auto"},
		{"claude with --add-dir /", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--add-dir", "/", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}, "--add-dir must be /prdash"},
		{"claude with --add-dir=/etc", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--add-dir=/etc", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}, "--add-dir must be /prdash"},
		{"claude with bypassPermissions", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "bypassPermissions", "hi"}, "must be auto"},
		{"claude with --tools default", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools", "default", "--permission-mode", "auto", "hi"}, "--tools must be"},
		{"claude with --tools=Bash", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools=Bash", "--permission-mode", "auto", "hi"}, "--tools must be"},
		{"claude without --tools", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--permission-mode", "auto", "hi"}, "argv lacks --tools"},
		{"claude without permission mode", claude, []string{"claude", "--restricted", "--strict-mcp-config", "hi"}, "--permission-mode"},
		{"prompt starting with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "-hi"}, "-hi"},
		{"prompt after --", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "--", "hi"}, "--"},
		{"two positionals", claude, append(slices.Clone(cArgv), "more"), "positional"},
		{"no positional", claude, cArgv[:len(cArgv)-1], "no prompt"},
		{"positional not last", claude, []string{"claude", "--restricted", "hi", "--strict-mcp-config", "--tools", claudeInteractiveTools, "--permission-mode", "auto"}, "last"},
		{"model value starts with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model", "--tools", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}, "--model"},
		{"model = value starts with -", claude, []string{"claude", "--restricted", "--strict-mcp-config", "--model=-x", "--tools", claudeInteractiveTools, "--permission-mode", "auto", "hi"}, "--model"},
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

func testSession() Session {
	return Session{Prompt: "fix it", Model: "opus", WorkDir: "/w", ContextDir: "/c", OutDir: "/o", BaseStart: "aaa", PRStart: "bbb"}
}

// containsSeq reports whether want appears in argv as a contiguous run.
func containsSeq(argv, want []string) bool {
	for i := 0; i+len(want) <= len(argv); i++ {
		if slices.Equal(argv[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

func TestInteractiveArgvMounts(t *testing.T) {
	claude, codex := interactiveEngines()
	s := testSession()
	argv := claude.interactiveArgv(s, "prdash-12345678", launch{vars: []string{baseURLVar}})
	if !slices.Equal(argv[:6], []string{"container", "run", "--rm", "-it", "--name", "prdash-12345678"}) {
		t.Errorf("prefix = %q", argv[:6])
	}
	for _, seq := range [][]string{
		{"-v", "/w:/work"}, {"-v", "/c:/prdash:ro"}, {"-v", "/o:/out"}, {"-w", "/work"},
		{"-e", tokenVar}, {"-e", baseURLVar},
		{"-e", "GIT_AUTHOR_NAME"}, {"-e", "GIT_AUTHOR_EMAIL"}, {"-e", "GIT_COMMITTER_NAME"}, {"-e", "GIT_COMMITTER_EMAIL"},
		{defaultImage, "sh", "-c", interactiveWrap, "sh", "/out", "aaa", "bbb"},
	} {
		if !containsSeq(argv, seq) {
			t.Errorf("argv lacks %q: %q", seq, argv)
		}
	}
	for i, a := range argv[:len(argv)-1] {
		if a == "-e" && strings.Contains(argv[i+1], "=") {
			t.Errorf("-e %q carries a value", argv[i+1])
		}
	}
	harness := claude.interactiveHarness("opus", "fix it")
	if tail := argv[len(argv)-len(harness):]; !slices.Equal(tail, harness) {
		t.Errorf("argv ends %q, want the harness %q", tail, harness)
	}

	s.Model = ""
	argv = codex.interactiveArgv(s, "prdash-12345678", launch{})
	if !containsSeq(argv, []string{"-e", codexAuthVar}) || !containsSeq(argv, []string{"-e", codexConfigVar}) {
		t.Errorf("codex argv lacks the sign-in vars: %q", argv)
	}
	if slices.Contains(argv, codexSetup) || slices.Contains(argv, tokenVar) {
		t.Errorf("codex argv = %q", argv)
	}
	if !slices.Equal(argv[len(argv)-3:], []string{"codex", "--dangerously-bypass-approvals-and-sandbox", "fix it"}) {
		t.Errorf("codex argv ends %q", argv[len(argv)-3:])
	}
}

// fakeTerm records one TermExec call and returns err.
type fakeTerm struct {
	argv, env []string
	err       error
	b         *fakeBroker // revoked count at the time of the call
	revokedAt int
}

func (f *fakeTerm) run(_ context.Context, argv, env []string) error {
	f.argv, f.env = argv, env
	if f.b != nil {
		f.revokedAt = f.b.revoked
	}
	return f.err
}

const (
	sha1 = "1111111111111111111111111111111111111111"
	sha2 = "2222222222222222222222222222222222222222"
)

func realSession() Session {
	return Session{Prompt: "fix it", Model: "opus", WorkDir: "/w", ContextDir: "/c", OutDir: "/o", BaseStart: sha1, PRStart: sha2}
}

func TestRunInteractiveTermFiltered(t *testing.T) {
	for _, tc := range []struct{ term, want string }{
		{"xterm-ghostty", "TERM=xterm-ghostty"},
		{"", ""},
		{"x;rm -rf /", ""},
		{"-oops", ""},
	} {
		resetHelpCache(t)
		t.Setenv(tokenVar, "tok-1234567890")
		t.Setenv("TERM", tc.term)
		claude, _ := interactiveEngines()
		f := &fakeExec{help: interactiveClaudeHelp}
		term := &fakeTerm{}
		if err := claude.RunInteractive(t.Context(), f.run, term.run, realSession()); err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, kv := range term.env {
			if strings.HasPrefix(kv, "TERM=") {
				got = kv
			}
		}
		if got != tc.want || (tc.want == "") == containsSeq(term.argv, []string{"-e", "TERM"}) {
			t.Errorf("TERM %q: env %q, argv %q; want %q", tc.term, got, term.argv, tc.want)
		}
	}
}

func TestRunInteractiveEnv(t *testing.T) {
	resetHelpCache(t)
	t.Setenv(tokenVar, "tok-1234567890")
	t.Setenv("PATH", "/bin")
	t.Setenv("HOME", "/fakehome")
	t.Setenv("SOMETHING_ELSE", "nope")
	t.Setenv("TERM", "xterm-256color")
	claude, _ := interactiveEngines()
	f := &fakeExec{help: interactiveClaudeHelp}
	term := &fakeTerm{}
	if err := claude.RunInteractive(t.Context(), f.run, term.run, realSession()); err != nil {
		t.Fatal(err)
	}
	if !containsSeq(term.argv, []string{"-e", "TERM"}) {
		t.Errorf("argv = %q, want -e TERM", term.argv)
	}
	want := []string{
		"PATH=/bin", "HOME=/fakehome", tokenVar + "=tok-1234567890", "TERM=xterm-256color",
		"GIT_AUTHOR_NAME=prdash interactive", "GIT_AUTHOR_EMAIL=interactive@prdash.invalid",
		"GIT_COMMITTER_NAME=prdash interactive", "GIT_COMMITTER_EMAIL=interactive@prdash.invalid",
	}
	if got := slices.Sorted(slices.Values(term.env)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Errorf("env = %q, want %q", term.env, want)
	}
	if !containsSeq(term.argv, []string{"sh", "/out", sha1, sha2}) || term.argv[len(term.argv)-1] != "fix it" {
		t.Errorf("argv = %q", term.argv)
	}

	t.Run("brokered", func(t *testing.T) {
		resetHelpCache(t)
		b := &fakeBroker{}
		term := &fakeTerm{b: b}
		start := time.Now()
		s := realSession()
		s.Broker = b
		if err := claude.RunInteractive(t.Context(), f.run, term.run, s); err != nil {
			t.Fatal(err)
		}
		ph := envValue(term.env, tokenVar)
		if !strings.HasPrefix(ph, claudePlaceholderPrefix) || strings.Contains(strings.Join(term.env, " "), "tok-1234567890") {
			t.Fatalf("env = %q", term.env)
		}
		if g := b.grants[ph]; g != [2]string{upstreamAnthropic, "tok-1234567890"} {
			t.Errorf("grant = %q", g)
		}
		if d := b.expires.Sub(start.Add(interactiveMaxSession)); d < -time.Second || d > time.Second {
			t.Errorf("grant expires %v, want about %v", b.expires, start.Add(interactiveMaxSession))
		}
		if envValue(term.env, "GIT_AUTHOR_NAME") != "prdash interactive" {
			t.Errorf("env = %q", term.env)
		}
		if term.revokedAt != 0 || b.revoked != 1 {
			t.Errorf("revoked %d times before term returned, %d after; want 0 and 1", term.revokedAt, b.revoked)
		}
	})
}

// tlsBroker is a fakeBroker serving HTTPS.
type tlsBroker struct{ fakeBroker }

func (*tlsBroker) URL() string { return "https://192.168.64.1:4567" }
func (*tlsBroker) CACertPEM() []byte {
	return []byte("-----BEGIN CERTIFICATE-----\nCA\n-----END CERTIFICATE-----\n")
}

func TestRunInteractiveCodexNeedsHTTPSBroker(t *testing.T) {
	resetHelpCache(t)
	writeAuth(t, codexHome(t), time.Now().Add(5*24*time.Hour))
	_, codex := interactiveEngines()
	b := &fakeBroker{}
	term := &fakeTerm{}
	s := realSession()
	s.Model, s.Broker = "", b
	err := codex.RunInteractive(t.Context(), (&fakeExec{help: interactiveCodexHelp}).run, term.run, s)
	if err == nil || !strings.Contains(err.Error(), "HTTPS") || term.argv != nil {
		t.Fatalf("err = %v, term ran: %v", err, term.argv != nil)
	}
	if len(b.grants) != 0 {
		t.Errorf("granted %d placeholders before refusing", len(b.grants))
	}
}

func TestRunInteractiveCodexBrokered(t *testing.T) {
	resetHelpCache(t)
	access := writeAuth(t, codexHome(t), time.Now().Add(5*24*time.Hour))
	_, codex := interactiveEngines()
	b := &tlsBroker{}
	term := &fakeTerm{}
	s := realSession()
	s.Model, s.Broker = "", b
	if err := codex.RunInteractive(t.Context(), (&fakeExec{help: interactiveCodexHelp}).run, term.run, s); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(append(term.env, term.argv...), " ")
	if strings.Contains(all, access) || strings.Contains(all, "real-refresh-secret") || strings.Contains(all, "sk-should-not-travel") {
		t.Fatalf("a real token reached the container: env %q", term.env)
	}
	if envValue(term.env, codexConfigVar) != codexInteractiveConfig(b.URL()) || len(b.grants) != 1 || b.revoked != 1 {
		t.Errorf("env = %q, grants %d, revoked %d", term.env, len(b.grants), b.revoked)
	}
	if envValue(term.env, caCertVar) != string(b.CACertPEM()) || !containsSeq(term.argv, []string{"-e", caCertVar}) {
		t.Errorf("CA not passed: env %q", term.env)
	}
}

func TestInteractiveWrapInstallsCA(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(caCertVar, "PRDASH-CA")
	agent := `[ -z "${` + caCertVar + `+x}" ] || exit 9
[ "$CODEX_CA_CERTIFICATE" = "$HOME/.prdash-ca.pem" ] || exit 8
grep -q PRDASH-CA "$CODEX_CA_CERTIFICATE" || exit 7`
	if code, _ := runWrap(t, dir, base, pr, agent); code != 0 {
		t.Fatalf("exit = %d", code)
	}
}

func TestRunInteractiveCancelStopsContainer(t *testing.T) {
	resetHelpCache(t)
	t.Setenv(tokenVar, "tok-1234567890")
	claude, _ := interactiveEngines()
	f := &fakeExec{help: interactiveClaudeHelp}
	ctx, cancel := context.WithCancel(t.Context())
	term := func(context.Context, []string, []string) error {
		cancel()
		return errors.New("signal: killed")
	}
	err := claude.RunInteractive(ctx, f.run, term, realSession())
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	calls := f.recorded()
	if last := calls[len(calls)-1].argv; len(last) != 3 || last[1] != "stop" || !strings.HasPrefix(last[2], "prdash-") {
		t.Errorf("last call = %q, want a container stop", last)
	}
}

func TestRunInteractiveScrubsError(t *testing.T) {
	resetHelpCache(t)
	const tok = "sk-ant-oat01-secretvalue"
	t.Setenv(tokenVar, tok)
	claude, _ := interactiveEngines()
	term := &fakeTerm{err: errors.New("exit status 1: leaked " + tok)}
	err := claude.RunInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run, term.run, realSession())
	if err == nil || strings.Contains(err.Error(), tok) || !strings.Contains(err.Error(), "leaked [redacted]") {
		t.Errorf("err = %v, want the token redacted", err)
	}
}

func exitStatus(t *testing.T, code string) error {
	t.Helper()
	err := exec.CommandContext(t.Context(), "sh", "-c", "exit "+code).Run()
	if ee := (*exec.ExitError)(nil); !errors.As(err, &ee) {
		t.Fatalf("err = %v", err)
	}
	return err
}

func TestRunInteractiveHarnessExit(t *testing.T) {
	t.Setenv(tokenVar, "tok-1234567890")
	claude, _ := interactiveEngines()
	for _, started := range []bool{true, false} {
		resetHelpCache(t)
		s := realSession()
		s.OutDir = t.TempDir()
		if started {
			if err := os.WriteFile(filepath.Join(s.OutDir, interactiveStarted), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		term := &fakeTerm{err: exitStatus(t, "3")}
		err := claude.RunInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run, term.run, s)
		var he *HarnessExitError
		if err == nil || errors.As(err, &he) != started {
			t.Errorf("started %v: err = %v (%T)", started, err, err)
		}
	}
}

func TestRunInteractiveRefusesBadSession(t *testing.T) {
	t.Setenv(tokenVar, "tok-1234567890")
	claude, _ := interactiveEngines()
	for name, mod := range map[string]func(*Session){
		"base not a sha":  func(s *Session) { s.BaseStart = "--upload-pack=x" },
		"pr empty":        func(s *Session) { s.PRStart = "" },
		"work dir colon":  func(s *Session) { s.WorkDir = "/w:/etc" },
		"out dir empty":   func(s *Session) { s.OutDir = "" },
		"context dir rel": func(s *Session) { s.ContextDir = "c" },
	} {
		t.Run(name, func(t *testing.T) {
			resetHelpCache(t)
			s := realSession()
			mod(&s)
			term := &fakeTerm{}
			if err := claude.RunInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run, term.run, s); err == nil || term.argv != nil {
				t.Errorf("err = %v, term called = %v", err, term.argv != nil)
			}
		})
	}
}

// wrapRepo makes a repo with master (2 commits) and pr (1 more), pr checked
// out, isolated from the user's git config. It returns the repo, base and pr.
func wrapRepo(t *testing.T, files ...string) (dir, base, pr string) {
	t.Helper()
	for _, tool := range []string{"sh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not found", tool)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
	dir = t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	commit := func(file string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", file)
		git("commit", "-qm", file)
	}
	git("init", "-q", "-b", "master")
	commit("one")
	commit("two")
	for _, f := range files {
		commit(f)
	}
	git("checkout", "-q", "-b", "pr")
	commit("three")
	return dir, git("rev-parse", "master"), git("rev-parse", "pr")
}

// runWrap runs interactiveWrap in dir with agent as the harness, and
// returns its exit code and the out dir.
func runWrap(t *testing.T, dir, base, pr, agent string) (int, string) {
	t.Helper()
	out := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "sh", "-c", interactiveWrap, "sh", out, base, pr, "sh", "-c", agent)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	code := 0
	if ee := (*exec.ExitError)(nil); errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	t.Logf("wrapper output: %s", output)
	return code, out
}

// outTree lists out's entries: top-level names, and for directories the
// number of patches in them, as "name/=N".
func outTree(t *testing.T, out string) map[string]int {
	t.Helper()
	entries, err := os.ReadDir(out)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, e := range entries {
		if e.Name() == interactiveStarted {
			continue
		}
		if !e.IsDir() {
			got[e.Name()] = 0
			continue
		}
		patches, err := filepath.Glob(filepath.Join(out, e.Name(), "*.patch"))
		if err != nil {
			t.Fatal(err)
		}
		got[e.Name()+"/"] = len(patches)
	}
	return got
}

func checkTree(t *testing.T, out string, want map[string]int) {
	t.Helper()
	got := outTree(t, out)
	if len(got) != len(want) {
		t.Errorf("out = %v, want %v", got, want)
		return
	}
	for k, v := range want {
		if n, ok := got[k]; !ok || n != v {
			t.Errorf("out = %v, want %v", got, want)
			return
		}
	}
}

func TestInteractiveWrapExports(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	agent := `set -e
git checkout -q -b mine pr && echo c > c.txt && git add c.txt && git commit -qm c
git checkout -q pr && echo a > a.txt && git add a.txt && git commit -qm a
git checkout -q master && echo b > b.txt && git add b.txt && git commit -qm b
git checkout -q mine && echo dirty >> c.txt && echo new > untracked.txt && printf 'a\000b' > bin.dat`
	code, out := runWrap(t, dir, base, pr, agent)
	if code != 0 {
		t.Errorf("exit = %d", code)
	}
	checkTree(t, out, map[string]int{"pr/": 1, "master/": 1, "mine/": 1, "uncommitted.diff": 0})
	diff, err := os.ReadFile(filepath.Join(out, "uncommitted.diff"))
	if err != nil || !strings.Contains(string(diff), "+dirty") || !strings.Contains(string(diff), "untracked.txt") ||
		!strings.Contains(string(diff), "GIT binary patch") {
		t.Errorf("uncommitted.diff = %q, %v", diff, err)
	}
}

func TestInteractiveWrapSanitizesBranchNames(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	code, out := runWrap(t, dir, base, pr, `git checkout -q -b 'feat/x' && echo c > c.txt && git add c.txt && git commit -qm c`)
	if code != 0 {
		t.Errorf("exit = %d", code)
	}
	checkTree(t, out, map[string]int{"feat_x/": 1})
}

// A branch named like a file in the tree must still be exported: git would
// otherwise refuse the name as ambiguous.
func TestInteractiveWrapBranchNamedLikeFile(t *testing.T) {
	dir, base, pr := wrapRepo(t, "docs")
	code, out := runWrap(t, dir, base, pr, `git checkout -q -b docs && echo c > c.txt && git add c.txt && git commit -qm c`)
	if code != 0 {
		t.Errorf("exit = %d", code)
	}
	checkTree(t, out, map[string]int{"docs/": 1})
}

func TestInteractiveWrapHarnessFails(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	code, out := runWrap(t, dir, base, pr, `echo a > a.txt && git add a.txt && git commit -qm a; exit 3`)
	if code != 3 {
		t.Errorf("exit = %d, want 3", code)
	}
	checkTree(t, out, map[string]int{"pr/": 1})
}

func TestInteractiveWrapNoWork(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	code, out := runWrap(t, dir, base, pr, `true`)
	if code != 0 {
		t.Errorf("exit = %d", code)
	}
	checkTree(t, out, map[string]int{})
	if !harnessStarted(out) {
		t.Error("the wrapper did not mark the session started")
	}
}

// Ctrl-C in a cooked terminal reaches the whole foreground process group:
// here the wrapper and the harness, which dies of it. The wrapper must
// survive it and still export.
func TestInteractiveWrapSurvivesInterrupt(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	code, out := runWrap(t, dir, base, pr, `echo a > a.txt && git add a.txt && git commit -qm a
kill -INT $PPID; kill -INT $$; sleep 5`)
	if code == 0 {
		t.Errorf("exit = 0, want the harness's signal status")
	}
	checkTree(t, out, map[string]int{"pr/": 1})
}

// If codex's sign-in can't be written, the harness must not run without it.
func TestInteractiveWrapCodexSetupFails(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	home := filepath.Join(t.TempDir(), "home")
	touch := filepath.Join(t.TempDir(), "ran")
	if err := os.WriteFile(home, nil, 0o600); err != nil { // a file: mkdir fails
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv(codexAuthVar, `{"auth":1}`)
	t.Setenv(codexConfigVar, "a = 1")
	code, out := runWrap(t, dir, base, pr, `touch `+touch)
	if code == 0 {
		t.Error("exit = 0, want a failure")
	}
	if _, err := os.Stat(touch); err == nil {
		t.Error("the harness ran without its sign-in")
	}
	if harnessStarted(out) {
		t.Error("marked started")
	}
}

func TestInteractiveWrapCodexSetup(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(codexAuthVar, `{"auth":1}`)
	t.Setenv(codexConfigVar, "a = 1")
	// The harness must not see the variables, and must run as a child: the
	// wrapper still exports after it.
	agent := `[ -z "${` + codexAuthVar + `+x}" ] && [ -z "${` + codexConfigVar + `+x}" ] || exit 9
echo a > a.txt && git add a.txt && git commit -qm a`
	code, out := runWrap(t, dir, base, pr, agent)
	if code != 0 {
		t.Fatalf("exit = %d", code)
	}
	checkTree(t, out, map[string]int{"pr/": 1})
	for name, want := range map[string]string{"auth.json": `{"auth":1}`, "config.toml": "a = 1"} {
		p := filepath.Join(home, ".codex", name)
		got, err := os.ReadFile(p)
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", name, got, err)
		}
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode = %v, %v", name, fi.Mode(), err)
		}
	}
}

func TestInteractiveWrapClaudeState(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, tc := range []struct{ name, existing, want string }{
		{"fresh home", "", claudeInteractiveState},
		{"existing state kept", `{"mine":1}`, `{"mine":1}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			p := filepath.Join(home, ".claude.json")
			if tc.existing != "" {
				if err := os.WriteFile(p, []byte(tc.existing), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.CommandContext(t.Context(), "sh", "-c", interactiveWrap, "sh", t.TempDir(), base, pr, "claude", "hi")
			cmd.Dir = dir
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("wrapper: %v: %s", err, output)
			}
			got, err := os.ReadFile(p)
			if err != nil || string(got) != tc.want {
				t.Errorf(".claude.json = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestInteractiveWrapCAFailsClosed(t *testing.T) {
	dir, base, pr := wrapRepo(t)
	home := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(home, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home) // a file: nothing can be written under it
	t.Setenv(caCertVar, "PRDASH-CA")
	ran := filepath.Join(t.TempDir(), "ran")
	code, out := runWrap(t, dir, base, pr, "touch "+ran)
	if code == 0 {
		t.Error("wrapper succeeded without writing the CA")
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the harness ran")
	}
	if _, err := os.Stat(filepath.Join(out, interactiveStarted)); err == nil {
		t.Error("the started marker was written")
	}
}

func TestGitIdentity(t *testing.T) {
	for _, tc := range []struct{ name, email, wantName, wantEmail string }{
		{"Pat Example", "pat@example.com", "Pat Example", "pat@example.com"},
		{"", "pat@example.com", interactiveGitName, interactiveGitEmail},
		{"Pat", "", interactiveGitName, interactiveGitEmail},
		{"Pat\nEvil", "pat@example.com", interactiveGitName, interactiveGitEmail},
		{"Pat", "<pat@example.com>", interactiveGitName, interactiveGitEmail},
		{strings.Repeat("x", 201), "pat@example.com", interactiveGitName, interactiveGitEmail},
	} {
		n, e := GitIdentity(tc.name, tc.email)
		if n != tc.wantName || e != tc.wantEmail {
			t.Errorf("GitIdentity(%q, %q) = %q, %q", tc.name, tc.email, n, e)
		}
	}
}

func TestRunInteractiveUsesGivenIdentity(t *testing.T) {
	resetHelpCache(t)
	t.Setenv(tokenVar, "tok-1234567890")
	claude, _ := interactiveEngines()
	term := &fakeTerm{}
	s := realSession()
	s.GitName, s.GitEmail = "Pat Example", "pat@example.com"
	if err := claude.RunInteractive(t.Context(), (&fakeExec{help: interactiveClaudeHelp}).run, term.run, s); err != nil {
		t.Fatal(err)
	}
	if envValue(term.env, "GIT_AUTHOR_NAME") != "Pat Example" || envValue(term.env, "GIT_COMMITTER_EMAIL") != "pat@example.com" {
		t.Errorf("env = %q", term.env)
	}
}
