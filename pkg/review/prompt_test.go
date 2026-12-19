package review

import (
	"strings"
	"testing"

	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/persona"
)

func TestBuildPrompt(t *testing.T) {
	meta := github.PRMeta{Repo: "o/r", Number: 7, Title: "Fix the thing", Author: "alice", Body: "desc", BaseRef: "master"}
	p := persona.Persona{Name: "sec", Context: persona.ContextDiff, Body: "Look for injection."}
	got, trunc := BuildPrompt(meta, "+x\n", p)
	if trunc {
		t.Fatal("truncated")
	}
	for _, w := range []string{"untrusted", "Fix the thing", "alice", "Look for injection.", "VERDICT: green | yellow | red", "Do not give green merely"} {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q", w)
		}
	}
	if strings.Contains(got, "working directory") {
		t.Error("diff persona told about a checkout")
	}
	p.Context = persona.ContextRepo
	got, _ = BuildPrompt(meta, "+x\n", p)
	if !strings.Contains(got, "working directory") || !strings.Contains(got, "master") {
		t.Error("repo persona not told about the checkout")
	}
}

func TestBuildPromptTruncates(t *testing.T) {
	line := strings.Repeat("a", 99) + "\n"
	diff := strings.Repeat(line, 3000) // 300,000 bytes
	got, trunc := BuildPrompt(github.PRMeta{}, diff, persona.Persona{})
	if !trunc || !strings.Contains(got, "\n[diff truncated by prdash]\n") {
		t.Fatal("not truncated")
	}
	if len(got) > 201_000+len(preamble)+len(contract)+1000 {
		t.Fatalf("too long: %d", len(got))
	}
	if strings.Count(got, "a") > 200_000 {
		t.Fatal("diff not cut")
	}
	got, trunc = BuildPrompt(github.PRMeta{}, strings.Repeat("b", 200_000), persona.Persona{})
	if trunc || strings.Contains(got, "truncated by") {
		t.Fatal("exactly the limit must not truncate")
	}
}
