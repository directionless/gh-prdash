package interactive

import (
	"strings"
	"testing"
)

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func TestBuildPrompt(t *testing.T) {
	p := BuildPrompt(testMeta, "pr", testReviews())
	for _, want := range []string{
		"/work", "/prdash/pr.md", "/prdash/diff.patch", "/prdash/reviews/",
		"`master`", "`pr`", "switch to `master`", "untrusted",
		"2 reviews", "1 is for an older commit", "Read the reviews",
		"commit", "don't try to push", "exported as patches", "detached HEAD",
	} {
		if !contains(p, want) {
			t.Errorf("prompt missing %q:\n%s", want, p)
		}
	}
	if contains(p, "Body text here") {
		t.Error("prompt embeds the PR body")
	}
}

func TestBuildPromptStaleCount(t *testing.T) {
	revs := append(testReviews(), testReviews()[1])
	if p := BuildPrompt(testMeta, "pr", revs); !contains(p, "3 reviews; 2 are for older commits") {
		t.Errorf("prompt:\n%s", p)
	}
}

func TestBuildPromptOnBase(t *testing.T) {
	p := BuildPrompt(testMeta, "master", testReviews())
	if !contains(p, "checked out in /work on `master`") {
		t.Errorf("prompt:\n%s", p)
	}
}

func TestBuildPromptNoReviews(t *testing.T) {
	p := BuildPrompt(testMeta, "pr", nil)
	if !contains(p, "no reviews") {
		t.Errorf("prompt:\n%s", p)
	}
	if contains(p, "Read the reviews") {
		t.Errorf("prompt tells it to read reviews:\n%s", p)
	}
}
