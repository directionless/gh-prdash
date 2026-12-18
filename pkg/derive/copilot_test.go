package derive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCopilotVerdictFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/copilot/*.md")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no fixtures found")
	}
	want := map[string]Verdict{
		"green":  VerdictGreen,
		"yellow": VerdictYellow,
		"blue":   VerdictBlue,
		"failed": VerdictFailed,
	}
	for _, f := range files {
		name := filepath.Base(f)
		prefix, _, _ := strings.Cut(name, "-")
		exp, ok := want[prefix]
		if !ok {
			t.Fatalf("fixture %s has unknown prefix", name)
		}
		t.Run(name, func(t *testing.T) {
			body, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if got := ParseCopilotVerdict(string(body)); got != exp {
				t.Errorf("got %s, want %s", got, exp)
			}
		})
	}
}

func TestParseCopilotVerdictSynthetic(t *testing.T) {
	tests := []struct {
		name string
		body string
		want Verdict
	}{
		{"red", "<!-- ccr-overview-v2 -->\n\n### 🔴 Something", VerdictRed},
		{"empty", "", VerdictUnknown},
		{"lgtm", "LGTM", VerdictUnknown},
		{"new emoji", "<!-- ccr-overview-v2 -->\n\n### 🟣 New thing", VerdictUnknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseCopilotVerdict(tt.body); got != tt.want {
				t.Errorf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestVerdictString(t *testing.T) {
	want := map[Verdict]string{
		VerdictNone: "none", VerdictGreen: "green", VerdictYellow: "yellow", VerdictBlue: "blue",
		VerdictRed: "red", VerdictFailed: "failed", VerdictUnknown: "unknown",
	}
	for v, s := range want {
		if v.String() != s {
			t.Errorf("%d: got %q, want %q", int(v), v.String(), s)
		}
	}
}
