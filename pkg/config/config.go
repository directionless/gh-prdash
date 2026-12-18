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
)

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
