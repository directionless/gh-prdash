package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	codexName = "codex"
	// codexAuthVar carries the container's auth.json into the container.
	codexAuthVar = "PRDASH_CODEX_AUTH"
	// codexConfigVar carries the container's config.toml.
	codexConfigVar = "PRDASH_CODEX_CONFIG"
	// codexRefreshMargin: an access token with less than this left is
	// refreshed on the host first. Codex refreshes on its own once its last
	// refresh is 8 days old, and tokens last 10, so this is the point where
	// running codex on the host actually refreshes.
	codexRefreshMargin  = 48 * time.Hour
	codexRefreshTimeout = 2 * time.Minute
	// codexNoRefresh replaces the refresh token in the container's copy.
	// Codex needs the field; the container never refreshes.
	codexNoRefresh = "disabled-in-container"
)

// builtinCodexCommand is the built-in codex engine's command. Its sandbox
// args and the final "-" (prompt on stdin) are added by inner.
var builtinCodexCommand = []string{
	"codex", "exec", "--ephemeral", "--ignore-rules", "--skip-git-repo-check", "--color", "never",
}

// codexWriteSignIn is the shell that writes auth.json and config.toml from
// codexAuthVar and codexConfigVar into the container's own HOME, mode 0600.
// It sets the umask, so the interactive wrapper runs it in a subshell.
const codexWriteSignIn = `umask 077 && mkdir -p "$HOME/.codex" && ` +
	`printf '%s' "$` + codexAuthVar + `" > "$HOME/.codex/auth.json" && ` +
	`printf '%s' "$` + codexConfigVar + `" > "$HOME/.codex/config.toml"`

// codexUnset drops the sign-in variables once the files are written.
const codexUnset = `unset ` + codexAuthVar + ` ` + codexConfigVar

// codexSetup runs in the container before codex: it writes the sign-in
// files, drops the variables, and runs the command given as its arguments.
const codexSetup = codexWriteSignIn + ` && ` + codexUnset + ` && exec "$@"`

// codexConfig is the container's config.toml. It turns off what a review
// doesn't need and would only send elsewhere: analytics events, ChatGPT
// apps (connectors, and their MCP endpoint), and plugins. With a broker it
// also points codex at it: a model provider using the ChatGPT sign-in on
// the broker's Codex endpoint, and the broker for the rest of the ChatGPT
// backend. Each key was checked against codex 0.179 by watching its
// requests; see docs/token-proxy.md.
func codexConfig(brokerURL string) string {
	var b strings.Builder
	if brokerURL != "" {
		root := brokerURL + "/" + upstreamOpenAI
		b.WriteString("model_provider = " + quote(codexProvider) + "\n")
		b.WriteString("chatgpt_base_url = " + quote(root+"/") + "\n")
	}
	b.WriteString("\n[analytics]\nenabled = false\n")
	b.WriteString("\n[features]\napps = false\nplugins = false\n")
	if brokerURL != "" {
		root := brokerURL + "/" + upstreamOpenAI
		b.WriteString("\n[model_providers." + codexProvider + "]\n")
		b.WriteString("name = " + quote(codexProvider) + "\n")
		b.WriteString("base_url = " + quote(root+"/codex") + "\n")
		b.WriteString("wire_api = \"responses\"\nrequires_openai_auth = true\n")
	}
	return b.String()
}

// codexInteractiveConfig is the container's config.toml for an interactive
// codex session: codexConfig's privacy settings, /work trusted (so the TUI
// opens on the prompt instead of asking), and, with a broker, the built-in
// openai provider pointed at it with openai_base_url. The TUI's start-up
// workspace check (account routing) fails with codexConfig's custom
// [model_providers.prdash]; the requests and broker routes are the same.
func codexInteractiveConfig(brokerURL string, debug bool) string {
	var b strings.Builder
	if debug {
		// For prdash -debug: codex's own log, kept in the out dir.
		b.WriteString("log_dir = \"/out/codex-log\"\n")
	}
	if brokerURL != "" {
		root := brokerURL + "/" + upstreamOpenAI
		b.WriteString("openai_base_url = " + quote(root+"/codex") + "\n")
		b.WriteString("chatgpt_base_url = " + quote(root+"/") + "\n")
	}
	b.WriteString("\n[analytics]\nenabled = false\n")
	b.WriteString("\n[features]\napps = false\nplugins = false\n")
	b.WriteString("\n[projects.\"/work\"]\ntrust_level = \"trusted\"\n")
	return b.String()
}

// IsCodex reports whether the engine runs the codex CLI, and so gets its
// safety check and, in a container, the container's sign-in.
func (e Engine) IsCodex() bool {
	return len(e.Command) > 0 && strings.EqualFold(filepath.Base(e.Command[0]), codexName)
}

// codexSandboxArgs: in a container the container is the sandbox, so codex's
// own is off (it can't run there anyway), and the only config is the one
// prdash writes. On the host commands are read-only and the user's config
// is ignored.
func (e Engine) codexSandboxArgs() []string {
	if e.Sandbox == SandboxContainer {
		return []string{"--dangerously-bypass-approvals-and-sandbox"}
	}
	return []string{"--ignore-user-config", "--sandbox", "read-only"}
}

// codexCreds is the container's copy of the host's codex sign-in.
type codexCreds struct {
	json    string    // auth.json for the container: no refresh token, no API key
	exp     time.Time // when its access token expires
	secrets []string  // values scrubbed from engine output
}

var (
	codexMu     sync.Mutex // guards codexCached and serializes refreshes
	codexCached *codexCreds
	codexNow    = time.Now

	// codexSecrets has its own lock: scrub runs inside a refresh.
	codexSecretsMu sync.Mutex
	codexSecrets   []string
)

// codexAuth returns the auth.json for a codex container. It reads the
// host's sign-in, and when its access token has less than
// codexRefreshMargin left, runs codex on the host so codex refreshes it.
// It is checked before every review, so a long run stays signed in.
func codexAuth(ctx context.Context, run Exec) (string, error) {
	codexMu.Lock()
	defer codexMu.Unlock()
	if c := codexCached; c != nil && c.exp.Sub(codexNow()) > codexRefreshMargin {
		return c.json, nil
	}
	c, err := loadCodexAuth()
	if err != nil {
		return "", err
	}
	if c.exp.Sub(codexNow()) <= codexRefreshMargin {
		slog.Info("refreshing the codex sign-in on the host", "expires", c.exp.Local().Format(time.RFC3339))
		if err := refreshCodex(ctx, run); err != nil {
			return "", fmt.Errorf("refresh the codex sign-in: %w", err)
		}
		if c, err = loadCodexAuth(); err != nil {
			return "", err
		}
		if c.exp.Sub(codexNow()) <= codexRefreshMargin {
			return "", fmt.Errorf("codex's access token expires %s and running codex didn't refresh it; run `codex login`", c.exp.Local().Format(time.RFC3339))
		}
	}
	codexCached = c
	codexSecretsMu.Lock()
	codexSecrets = append(codexSecrets, c.secrets...)
	codexSecretsMu.Unlock()
	return c.json, nil
}

// codexAuthPath is $CODEX_HOME/auth.json, else ~/.codex/auth.json.
func codexAuthPath() (string, error) {
	if h := os.Getenv("CODEX_HOME"); h != "" {
		return filepath.Join(h, "auth.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(home, ".codex", "auth.json"), nil
}

// loadCodexAuth reads the host's auth.json and makes the container's copy:
// the refresh token replaced and any API key removed, other fields kept.
func loadCodexAuth() (*codexCreds, error) {
	path, err := codexAuthPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("no codex sign-in at %s: run `codex login` (with cli_auth_credentials_store = \"file\" if it keeps it in the keychain)", path)
	}
	if err != nil {
		return nil, fmt.Errorf("read codex sign-in: %w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse codex sign-in %s: %w", path, err)
	}
	if mode, _ := m["auth_mode"].(string); mode != "chatgpt" {
		return nil, fmt.Errorf("codex is signed in with %q, not a ChatGPT account: run `codex login`", mode)
	}
	tokens, _ := m["tokens"].(map[string]any)
	access, _ := tokens["access_token"].(string)
	if access == "" {
		return nil, fmt.Errorf("codex sign-in %s has no access token: run `codex login`", path)
	}
	exp, err := jwtExpiry(access)
	if err != nil {
		return nil, fmt.Errorf("codex access token: %w", err)
	}
	c := &codexCreds{exp: exp, secrets: []string{access}}
	if id, _ := tokens["id_token"].(string); id != "" {
		c.secrets = append(c.secrets, id)
	}
	tokens["refresh_token"] = codexNoRefresh
	delete(m, "OPENAI_API_KEY")
	out, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode codex sign-in: %w", err)
	}
	c.json = string(out)
	return c, nil
}

// jwtExpiry reads a JWT's exp claim. The signature isn't checked: the token
// is our own, and only its expiry is wanted.
func jwtExpiry(tok string) (time.Time, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return time.Time{}, errors.New("not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, fmt.Errorf("decode JWT payload: %w", err)
	}
	var claims struct {
		Exp int64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp == 0 {
		return time.Time{}, errors.New("JWT has no exp claim")
	}
	return time.Unix(claims.Exp, 0), nil
}

// refreshCodex runs a trivial codex prompt on the host, in an empty temp
// dir with read-only commands: codex refreshes its sign-in before it runs.
func refreshCodex(ctx context.Context, run Exec) error {
	dir, err := os.MkdirTemp("", "prdash-codex-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	rctx, cancel := context.WithTimeout(ctx, codexRefreshTimeout)
	defer cancel()
	argv := []string{"codex", "exec", "--ephemeral", "--ignore-user-config", "--ignore-rules", "--skip-git-repo-check", "--sandbox", "read-only", "reply ok"}
	_, err = run(rctx, argv, dir, nil, "")
	return err
}

// codexSecretValues are the codex token values seen this run.
func codexSecretValues() []string {
	codexSecretsMu.Lock()
	defer codexSecretsMu.Unlock()
	return append([]string(nil), codexSecrets...)
}
