// Package persona loads persona files: the prompts that say what a review
// should look for.
package persona

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// Context says what the reviewing model gets to see.
type Context string

// Context values: the diff alone, or a checkout of the repo as well.
const (
	ContextDiff Context = "diff"
	ContextRepo Context = "repo"
)

// Persona is one loaded persona file.
type Persona struct {
	Name, Description string
	Context           Context
	// Engines are the engines that may run this persona, most preferred
	// first; nil means any.
	Engines []string
	Body    string
	// Rev is the first 12 hex characters of the SHA-256 of the file's bytes.
	Rev string
}

// LoadFile reads one persona file. The name is the file name without ".md".
func LoadFile(path string) (Persona, error) {
	base := filepath.Base(path)
	name := strings.TrimSuffix(base, ".md")
	if !config.ValidName(name) {
		return Persona{}, fmt.Errorf("persona file %s: name %q must match ^[a-z0-9][a-z0-9_-]*$", base, name)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Persona{}, fmt.Errorf("persona file %s: %w", base, err)
	}
	fields, body, err := reviews.SplitFrontmatter(data)
	if err != nil {
		return Persona{}, fmt.Errorf("persona file %s: %w", base, err)
	}
	ctx := Context(fields["context"])
	switch ctx {
	case "":
		ctx = ContextDiff
	case ContextDiff, ContextRepo:
	default:
		return Persona{}, fmt.Errorf("persona file %s: context %q must be diff or repo", base, ctx)
	}
	engines, err := parseEngines(fields["engines"])
	if err != nil {
		return Persona{}, fmt.Errorf("persona file %s: %w", base, err)
	}
	sum := sha256.Sum256(data)
	return Persona{
		Name:        name,
		Description: fields["description"],
		Context:     ctx,
		Engines:     engines,
		Body:        strings.TrimSpace(body),
		Rev:         hex.EncodeToString(sum[:])[:12],
	}, nil
}

// parseEngines splits a comma-separated engine list. Whether each engine is
// configured is checked when a review runs.
func parseEngines(s string) ([]string, error) {
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var out []string
	for _, n := range strings.Split(s, ",") {
		n = strings.TrimSpace(n)
		if !config.ValidName(n) {
			return nil, fmt.Errorf("engine %q must match ^[a-z0-9][a-z0-9_-]*$", n)
		}
		if slices.Contains(out, n) {
			return nil, fmt.Errorf("engine %q listed twice", n)
		}
		out = append(out, n)
	}
	return out, nil
}

// LoadDir loads every *.md file in dir, sorted by name.
func LoadDir(dir string) ([]Persona, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("personas directory %s does not exist: create it (copy personas.example/ to start) or set personas_dir in the config", dir)
	}
	if err != nil {
		return nil, fmt.Errorf("read personas directory: %w", err)
	}
	var out []Persona
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".md" {
			continue
		}
		p, err := LoadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Revs maps each persona's name to its Rev.
func Revs(ps []Persona) map[string]string {
	m := make(map[string]string, len(ps))
	for _, p := range ps {
		m[p.Name] = p.Rev
	}
	return m
}
