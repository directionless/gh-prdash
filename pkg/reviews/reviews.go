// Package reviews defines the on-disk format of stored LLM reviews and parses
// engine output.
package reviews

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Verdict is a persona's overall recommendation for a PR.
type Verdict string

// Verdict values. Unknown means the engine output did not follow the contract.
const (
	Green   Verdict = "green"
	Yellow  Verdict = "yellow"
	Red     Verdict = "red"
	Unknown Verdict = "unknown"
)

// WorseFirst returns a sort key that orders red before unknown before yellow
// before green.
func WorseFirst(v Verdict) int {
	switch v {
	case Red:
		return 0
	case Yellow:
		return 2
	case Green:
		return 3
	default:
		return 1
	}
}

func validVerdict(v Verdict) bool {
	return v == Green || v == Yellow || v == Red || v == Unknown
}

// Review is one stored review of one PR head by one engine and persona.
type Review struct {
	Engine     string
	Persona    string
	PersonaRev string
	Model      string
	Truncated  bool
	HeadSHA    string
	Verdict    Verdict
	Summary    string
	CreatedAt  time.Time
	Details    string // body
}

const fence = "---"

// oneLine collapses a value to a single trimmed line.
func oneLine(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
	return strings.TrimSpace(s)
}

// Marshal renders the review file: flat frontmatter, then the details body.
func (r Review) Marshal() []byte {
	var b bytes.Buffer
	b.WriteString(fence + "\n")
	field := func(k, v string) { b.WriteString(k + ": " + oneLine(v) + "\n") }
	field("engine", r.Engine)
	field("persona", r.Persona)
	field("persona_rev", r.PersonaRev)
	field("model", r.Model)
	if r.Truncated {
		field("truncated", "true")
	}
	field("head_sha", r.HeadSHA)
	field("verdict", string(r.Verdict))
	field("summary", r.Summary)
	field("created_at", r.CreatedAt.UTC().Format(time.RFC3339))
	b.WriteString(fence + "\n")
	b.WriteString(r.Details)
	return b.Bytes()
}

// SplitFrontmatter parses flat "key: value" frontmatter between "---" lines at
// the top of data. Data that does not start with a "---" line has no
// frontmatter: it returns an empty map and all of data as the body. An opening
// line without a closing one is an error. Each line splits on its first ": ".
func SplitFrontmatter(data []byte) (map[string]string, string, error) {
	fields := map[string]string{}
	s := string(data)
	first, rest, _ := strings.Cut(s, "\n")
	if strings.TrimRight(first, "\r") != fence {
		return fields, s, nil
	}
	for {
		if rest == "" {
			return nil, "", errors.New("unterminated frontmatter")
		}
		line, next, _ := strings.Cut(rest, "\n")
		rest = next
		line = strings.TrimRight(line, "\r")
		if line == fence {
			return fields, rest, nil
		}
		if k, v, ok := strings.Cut(line, ": "); ok {
			fields[strings.TrimSpace(k)] = strings.TrimSpace(v)
		} else if k, ok := strings.CutSuffix(line, ":"); ok {
			fields[strings.TrimSpace(k)] = ""
		}
	}
}

// Parse reads a review file written by Marshal.
func Parse(data []byte) (Review, error) {
	if !bytes.HasPrefix(data, []byte(fence+"\n")) && !bytes.HasPrefix(data, []byte(fence+"\r\n")) {
		return Review{}, errors.New("missing frontmatter")
	}
	f, body, err := SplitFrontmatter(data)
	if err != nil {
		return Review{}, err
	}
	created, err := time.Parse(time.RFC3339, f["created_at"])
	if err != nil {
		return Review{}, fmt.Errorf("bad created_at: %w", err)
	}
	v := Verdict(f["verdict"])
	if !validVerdict(v) {
		return Review{}, fmt.Errorf("bad verdict %q", f["verdict"])
	}
	return Review{
		Engine:     f["engine"],
		Persona:    f["persona"],
		PersonaRev: f["persona_rev"],
		Model:      f["model"],
		Truncated:  f["truncated"] == "true",
		HeadSHA:    f["head_sha"],
		Verdict:    v,
		Summary:    f["summary"],
		CreatedAt:  created,
		Details:    body,
	}, nil
}
