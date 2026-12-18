// Package derive turns raw GitHub PR data into dashboard state.
package derive

import "strings"

// Verdict is the outcome of a Copilot review.
type Verdict int

// Verdict values. The zero value is VerdictNone (no Copilot review).
const (
	VerdictNone Verdict = iota
	VerdictGreen
	VerdictYellow
	VerdictBlue
	VerdictRed
	VerdictFailed
	VerdictUnknown
)

// String returns the lowercase name of the verdict.
func (v Verdict) String() string {
	switch v {
	case VerdictNone:
		return "none"
	case VerdictGreen:
		return "green"
	case VerdictYellow:
		return "yellow"
	case VerdictBlue:
		return "blue"
	case VerdictRed:
		return "red"
	case VerdictFailed:
		return "failed"
	default:
		return "unknown"
	}
}

var failurePrefixes = []string{
	"Copilot was unable to review this pull request",
	"Copilot encountered an error and was unable to review",
}

var headingEmoji = map[string]Verdict{
	"🟢": VerdictGreen,
	"🟡": VerdictYellow,
	"🔵": VerdictBlue,
	"🔴": VerdictRed,
}

// ParseCopilotVerdict classifies the body of a Copilot review. It never
// returns VerdictNone; callers use that when there is no Copilot review.
func ParseCopilotVerdict(body string) Verdict {
	trimmed := strings.TrimSpace(body)
	for _, p := range failurePrefixes {
		if strings.HasPrefix(trimmed, p) {
			return VerdictFailed
		}
	}
	for _, line := range strings.Split(body, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "### ")
		if !ok {
			continue
		}
		for emoji, v := range headingEmoji {
			if strings.HasPrefix(rest, emoji) {
				return v
			}
		}
		return VerdictUnknown
	}
	return VerdictUnknown
}
