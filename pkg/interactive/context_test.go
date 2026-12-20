package interactive

import (
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

var testMeta = github.PRMeta{
	Repo: "o/r", Number: 7, Title: "Fix the thing", Body: "Body text here",
	Author: "alice", HeadSHA: "aaaaaaaa11112222", BaseRef: "master",
}

func testReviews() []reviews.Review {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	return []reviews.Review{
		{Engine: "claude", Persona: "security", PersonaRev: "abc", Model: "opus", HeadSHA: "aaaaaaaa11112222",
			Verdict: reviews.Green, Summary: "fine", CreatedAt: at, Details: "all good"},
		{Engine: "codex", Persona: "bugs", PersonaRev: "def", Model: "m", HeadSHA: "bbbbbbbb33334444",
			Verdict: reviews.Red, Summary: "bad", CreatedAt: at, Details: "broken"},
	}
}

func TestWriteContext(t *testing.T) {
	dir := t.TempDir()
	key := reviews.PRKey{Host: "github.com", Owner: "o", Repo: "r", Number: 7}
	diff := "diff --git a/x b/x\n+line\n\n"
	revs := testReviews()
	if err := WriteContext(dir, key, testMeta, diff, revs); err != nil {
		t.Fatal(err)
	}
	pr, err := os.ReadFile(filepath.Join(dir, "pr.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"o/r", "7", "Fix the thing", "alice", "master", "aaaaaaaa11112222", "Body text here"} {
		if !contains(string(pr), want) {
			t.Errorf("pr.md missing %q:\n%s", want, pr)
		}
	}
	got, err := os.ReadFile(filepath.Join(dir, "diff.patch"))
	if err != nil || string(got) != diff {
		t.Errorf("diff.patch = %q, %v", got, err)
	}
	ents, err := os.ReadDir(filepath.Join(dir, "reviews"))
	if err != nil || len(ents) != 2 {
		t.Fatalf("reviews dir: %v, %d entries", err, len(ents))
	}
	for _, r := range revs {
		name := path.Base(reviews.Path(key, r.Engine, r.Persona, r.HeadSHA))
		data, err := os.ReadFile(filepath.Join(dir, "reviews", name))
		if err != nil {
			t.Fatal(err)
		}
		back, err := reviews.Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		if back.Engine != r.Engine || back.Persona != r.Persona || back.HeadSHA != r.HeadSHA || back.Verdict != r.Verdict || back.Details != r.Details {
			t.Errorf("round trip: %+v != %+v", back, r)
		}
	}
	for _, p := range []string{"pr.md", "diff.patch", "reviews"} {
		fi, _ := os.Stat(filepath.Join(dir, p))
		want := os.FileMode(0o644)
		if fi.IsDir() {
			want = 0o755
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode = %v, want %v", p, fi.Mode().Perm(), want)
		}
	}
}

func TestWriteContextNoReviews(t *testing.T) {
	dir := t.TempDir()
	if err := WriteContext(dir, reviews.PRKey{Host: "github.com", Owner: "o", Repo: "r", Number: 7}, testMeta, "d", nil); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(filepath.Join(dir, "reviews"))
	if err != nil || len(ents) != 0 {
		t.Errorf("reviews: %v, %d entries", err, len(ents))
	}
}
