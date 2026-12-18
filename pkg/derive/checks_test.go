package derive

import (
	"regexp"
	"testing"

	"github.com/directionless/osquery-review-dashboard/pkg/github"
)

var claPattern = regexp.MustCompile(`EasyCLA`)

func TestCLAStatus(t *testing.T) {
	tests := []struct {
		name    string
		checks  []github.Check
		pattern *regexp.Regexp
		want    Status
	}{
		{"nil pattern", []github.Check{{Name: "EasyCLA", State: github.CheckFail}}, nil, StatusNone},
		{"no match", []github.Check{{Name: "build", State: github.CheckPass}}, claPattern, StatusNone},
		{"fail", []github.Check{{Name: "EasyCLA", State: github.CheckFail}, {Name: "build", State: github.CheckPass}}, claPattern, StatusFail},
		{"pending", []github.Check{{Name: "EasyCLA", State: github.CheckPending}}, claPattern, StatusPending},
		{"pass", []github.Check{{Name: "EasyCLA", State: github.CheckPass}}, claPattern, StatusPass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CLAStatus(tt.checks, tt.pattern); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCIStatus(t *testing.T) {
	tests := []struct {
		name    string
		checks  []github.Check
		pattern *regexp.Regexp
		want    Status
	}{
		{"nil pattern covers all", []github.Check{{Name: "EasyCLA", State: github.CheckFail}}, nil, StatusFail},
		{"ignores CLA check", []github.Check{{Name: "EasyCLA", State: github.CheckFail}, {Name: "build", State: github.CheckPass}}, claPattern, StatusPass},
		{"neutral only", []github.Check{{Name: "x", State: github.CheckNeutral}}, nil, StatusNone},
		{"empty", nil, nil, StatusNone},
		{"pending among passes", []github.Check{{Name: "a", State: github.CheckPass}, {Name: "b", State: github.CheckPending}}, nil, StatusPending},
		{"fail beats pending", []github.Check{{Name: "a", State: github.CheckFail}, {Name: "b", State: github.CheckPending}}, nil, StatusFail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := CIStatus(tt.checks, tt.pattern); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}
