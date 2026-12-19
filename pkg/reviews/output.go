package reviews

import (
	"strings"
	"unicode"
)

// ParseOutput finds the output contract in an engine's stdout: a VERDICT line
// (green, yellow or red), a SUMMARY line, and details after an optional
// "## Details" heading. Anything else yields Unknown with the whole output as
// details; a verdict is never guessed. The summary has control characters
// removed (StripControl): it is printed to terminals.
func ParseOutput(out string) (v Verdict, summary, details string) {
	lines := strings.Split(out, "\n")
	vi := -1
	for i, l := range lines {
		val, ok := contractLine(l, "verdict")
		if !ok {
			continue
		}
		vi = i
		switch strings.ToLower(val) {
		case "green":
			v = Green
		case "yellow":
			v = Yellow
		case "red":
			v = Red
		default:
			return Unknown, "", out
		}
		break
	}
	if vi < 0 {
		return Unknown, "", out
	}
	for i := vi + 1; i < len(lines); i++ {
		val, ok := contractLine(lines[i], "summary")
		val = strings.TrimSpace(StripControl(val))
		if !ok || val == "" {
			continue
		}
		rest := lines[i+1:]
		for j, l := range rest {
			if strings.EqualFold(strings.TrimSpace(l), "## details") {
				rest = rest[j+1:]
				break
			}
		}
		return v, val, strings.TrimSpace(strings.Join(rest, "\n"))
	}
	return Unknown, "", out
}

// contractLine matches "KEY: value" case-insensitively, ignoring markdown bold.
func contractLine(line, key string) (string, bool) {
	l := strings.TrimSpace(strings.ReplaceAll(line, "**", ""))
	if len(l) < len(key)+1 || !strings.EqualFold(l[:len(key)], key) || l[len(key)] != ':' {
		return "", false
	}
	return strings.TrimSpace(l[len(key)+1:]), true
}

// StripControl makes untrusted text safe to print to a terminal: newlines
// become spaces and every other control character (escape sequences' ESC,
// BEL, C1 controls...) except tab is dropped.
func StripControl(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return ' '
		case r == '\t':
			return r
		case unicode.IsControl(r):
			return -1
		}
		return r
	}, s)
}
