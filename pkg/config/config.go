// Package config loads and validates the prdash configuration file.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	defaultCopilotLogin = "copilot-pull-request-reviewer"
	defaultListen       = "127.0.0.1:8765"
	defaultRefreshMins  = 5
	defaultReviewMins   = 10
	builtinEngine       = "claude"
	// maxJobs caps one engine's concurrent reviews. Each is a container.
	maxJobs = 16
)

// nameRE has no ".", so a review's file name, <engine>.<persona>.<sha>.md,
// splits one way only.
var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// ValidName reports whether s is a valid engine or persona name.
func ValidName(s string) bool { return nameRE.MatchString(s) }

// Engine is one configured review engine. The built-in claude engine may be
// configured without a Command (nil), keeping its built-in command, and so
// may codex; merging with the built-ins happens in the engine package.
type Engine struct {
	Name, Model    string
	Command        []string
	DiffArgs       []string
	RepoArgs       []string
	Sandbox        string // "container" | "none" | "" (engine default)
	Runtime, Image string // "" = defaults
	Jobs           int    // reviews run at once; 0 = default (1)
	Off            bool   // "jobs": 0 in the config: the engine runs nothing
}

// Repo is one watched repository.
type Repo struct {
	Owner, Name string
	CLACheck    *regexp.Regexp // nil = no CLA column for this repo
}

// String returns "owner/name".
func (r Repo) String() string { return r.Owner + "/" + r.Name }

// Config is the validated configuration.
type Config struct {
	Repos        []Repo
	CopilotLogin string
	IgnoreLogins []string
	Listen       string
	RefreshEvery time.Duration

	StoreURL      string // "" = no store: review refuses, column hidden
	PersonasDir   string // absolute
	Engines       []Engine
	ReviewTimeout time.Duration
	// TokenProxy gives engine containers placeholders instead of sign-in
	// tokens, swapped for the real ones by a proxy prdash runs. Default on.
	TokenProxy bool
}

type rawStore struct {
	URL string `json:"url"`
}

type rawEngine struct {
	Name     string   `json:"name"`
	Model    string   `json:"model"`
	Command  []string `json:"command"`
	DiffArgs []string `json:"diff_args"`
	RepoArgs []string `json:"repo_args"`
	Sandbox  string   `json:"sandbox"`
	Runtime  string   `json:"runtime"`
	Image    string   `json:"image"`
	Jobs     *int     `json:"jobs"`
}

type rawRepo struct {
	Repo     string `json:"repo"`
	CLACheck string `json:"cla_check"`
}

type rawConfig struct {
	Repos          []rawRepo `json:"repos"`
	CopilotLogin   string    `json:"copilot_login"`
	IgnoreLogins   []string  `json:"ignore_logins"`
	Listen         string    `json:"listen"`
	RefreshMinutes *int      `json:"refresh_minutes"`

	Store                *rawStore   `json:"store"`
	PersonasDir          string      `json:"personas_dir"`
	Engines              []rawEngine `json:"engines"`
	ReviewTimeoutMinutes *int        `json:"review_timeout_minutes"`
	TokenProxy           *bool       `json:"token_proxy"`
}

// DefaultPath returns $XDG_CONFIG_HOME/prdash/config.json, else
// ~/.config/prdash/config.json.
func DefaultPath() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "prdash", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("finding home directory: %w", err)
	}
	return filepath.Join(home, ".config", "prdash", "config.json"), nil
}

// Load reads, parses, applies defaults to and validates the config at path.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var raw rawConfig
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("parsing config %s: %w", path, err)
	}

	cfg := &Config{
		CopilotLogin: raw.CopilotLogin,
		IgnoreLogins: raw.IgnoreLogins,
		Listen:       raw.Listen,
		RefreshEvery: defaultRefreshMins * time.Minute,
	}
	if cfg.CopilotLogin == "" {
		cfg.CopilotLogin = defaultCopilotLogin
	}
	if cfg.Listen == "" {
		cfg.Listen = defaultListen
	}
	if raw.RefreshMinutes != nil {
		cfg.RefreshEvery = time.Duration(*raw.RefreshMinutes) * time.Minute
	}
	if raw.Store != nil {
		cfg.StoreURL = raw.Store.URL
	}
	cfg.TokenProxy = raw.TokenProxy == nil || *raw.TokenProxy
	cfg.ReviewTimeout = defaultReviewMins * time.Minute
	if raw.ReviewTimeoutMinutes != nil {
		cfg.ReviewTimeout = time.Duration(*raw.ReviewTimeoutMinutes) * time.Minute
	}
	personas, err := personasDir(raw.PersonasDir, path)
	if err != nil {
		return nil, err
	}
	cfg.PersonasDir = personas
	for _, re := range raw.Engines {
		e := Engine{
			Name: re.Name, Model: re.Model, Command: re.Command, DiffArgs: re.DiffArgs, RepoArgs: re.RepoArgs,
			Sandbox: re.Sandbox, Runtime: re.Runtime, Image: re.Image,
		}
		if re.Jobs != nil {
			e.Jobs, e.Off = *re.Jobs, *re.Jobs == 0
		}
		cfg.Engines = append(cfg.Engines, e)
	}
	for _, rr := range raw.Repos {
		repo, err := parseRepo(rr)
		if err != nil {
			return nil, err
		}
		cfg.Repos = append(cfg.Repos, repo)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// personasDir resolves personas_dir: "~/" expands to the home directory, and
// the default (or a relative value) is taken relative to the config file.
func personasDir(configured, configPath string) (string, error) {
	switch {
	case strings.HasPrefix(configured, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("finding home directory: %w", err)
		}
		return filepath.Join(home, configured[2:]), nil
	case configured == "":
		configured = "personas"
	}
	if filepath.IsAbs(configured) {
		return filepath.Clean(configured), nil
	}
	dir, err := filepath.Abs(filepath.Dir(configPath))
	if err != nil {
		return "", fmt.Errorf("resolving config directory: %w", err)
	}
	return filepath.Join(dir, configured), nil
}

func parseRepo(rr rawRepo) (Repo, error) {
	owner, name, ok := strings.Cut(rr.Repo, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return Repo{}, fmt.Errorf("repo %q must be of the form owner/name", rr.Repo)
	}
	r := Repo{Owner: owner, Name: name}
	if rr.CLACheck != "" {
		re, err := regexp.Compile(rr.CLACheck)
		if err != nil {
			return Repo{}, fmt.Errorf("repo %s: invalid cla_check: %w", rr.Repo, err)
		}
		r.CLACheck = re
	}
	return r, nil
}

// Validate checks the config after defaults are applied.
func (c *Config) Validate() error {
	if len(c.Repos) == 0 {
		return errors.New("config has no repos")
	}
	seen := map[string]bool{}
	for _, r := range c.Repos {
		k := strings.ToLower(r.String())
		if seen[k] {
			return fmt.Errorf("duplicate repo %s", r)
		}
		seen[k] = true
	}
	if c.RefreshEvery < time.Minute {
		return errors.New("refresh_minutes must be at least 1")
	}
	if c.ReviewTimeout < time.Minute {
		return errors.New("review_timeout_minutes must be at least 1")
	}
	if err := validateEngines(c.Engines); err != nil {
		return err
	}
	host, _, err := net.SplitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("invalid listen %q: %w", c.Listen, err)
	}
	if host != "localhost" {
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("listen %q must be a loopback address (127.0.0.1, ::1 or localhost)", c.Listen)
		}
	}
	return nil
}

func validateEngines(engines []Engine) error {
	seen := map[string]bool{}
	for _, e := range engines {
		if !ValidName(e.Name) {
			return fmt.Errorf("engine name %q must match %s", e.Name, nameRE)
		}
		if seen[e.Name] {
			return fmt.Errorf("duplicate engine %q", e.Name)
		}
		seen[e.Name] = true
		switch e.Sandbox {
		case "", "container", "none":
		default:
			return fmt.Errorf("engine %q: sandbox %q must be \"container\" or \"none\"", e.Name, e.Sandbox)
		}
		if e.Jobs < 0 || e.Jobs > maxJobs {
			return fmt.Errorf("engine %q: jobs must be between 0 (off) and %d", e.Name, maxJobs)
		}
		if e.Name != builtinEngine && e.Name != "codex" && len(e.Command) == 0 {
			return fmt.Errorf("engine %q: command is required", e.Name)
		}
	}
	return nil
}
