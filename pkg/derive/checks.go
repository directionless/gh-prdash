package derive

import (
	"regexp"

	"github.com/directionless/osquery-review-dashboard/pkg/github"
)

// Status is a rolled-up check result.
type Status string

// The statuses. StatusNone means there was nothing to roll up.
const (
	StatusPass    Status = "pass"
	StatusFail    Status = "fail"
	StatusPending Status = "pending"
	StatusNone    Status = "none"
)

// rollup combines check states: fail beats pending beats pass. Neutral checks
// are ignored, and no counted checks gives StatusNone.
func rollup(checks []github.Check, keep func(github.Check) bool) Status {
	out := StatusNone
	for _, c := range checks {
		if !keep(c) {
			continue
		}
		switch c.State {
		case github.CheckFail:
			return StatusFail
		case github.CheckPending:
			out = StatusPending
		case github.CheckPass:
			if out == StatusNone {
				out = StatusPass
			}
		case github.CheckNeutral:
		}
	}
	return out
}

// CLAStatus rolls up the checks whose name matches pattern. A nil pattern, or
// no matching check, gives StatusNone.
func CLAStatus(checks []github.Check, pattern *regexp.Regexp) Status {
	if pattern == nil {
		return StatusNone
	}
	return rollup(checks, func(c github.Check) bool { return pattern.MatchString(c.Name) })
}

// CIStatus rolls up the checks that do not match the CLA pattern.
func CIStatus(checks []github.Check, pattern *regexp.Regexp) Status {
	return rollup(checks, func(c github.Check) bool { return pattern == nil || !pattern.MatchString(c.Name) })
}
