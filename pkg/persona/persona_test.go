package persona

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	raw := "---\ndescription: checks things\ncontext: repo\nengines: codex, claude\n---\n\nLook hard.\n\n"
	p, err := LoadFile(write(t, dir, "sec.md", raw))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	want := Persona{
		Name: "sec", Description: "checks things", Context: ContextRepo,
		Engines: []string{"codex", "claude"},
		Body:    "Look hard.", Rev: hex.EncodeToString(sum[:])[:12],
	}
	if !reflect.DeepEqual(p, want) {
		t.Fatalf("got %+v\nwant %+v", p, want)
	}

	p, err = LoadFile(write(t, dir, "plain.md", "Just a body.\n"))
	if err != nil {
		t.Fatal(err)
	}
	if p.Context != ContextDiff || p.Body != "Just a body." || p.Description != "" || p.Engines != nil {
		t.Fatalf("got %+v", p)
	}
}

func TestLoadFileErrors(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct{ file, content string }{
		"bad context":  {"ok.md", "---\ncontext: both\n---\nx\n"},
		"bad name":     {"Bad.md", "x\n"},
		"unterminated": {"u.md", "---\ndescription: x\n"},
		"bad engine":   {"e.md", "---\nengines: claude, Codex\n---\nx\n"},
		"dup engine":   {"d.md", "---\nengines: claude,claude\n---\nx\n"},
	} {
		_, err := LoadFile(write(t, dir, tc.file, tc.content))
		if err == nil || !strings.Contains(err.Error(), tc.file) {
			t.Errorf("%s: err = %v, want one naming %s", name, err, tc.file)
		}
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "b.md", "B\n")
	write(t, dir, "a.md", "A\n")
	write(t, dir, "README.txt", "ignore me\n")
	ps, err := LoadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].Name != "a" || ps[1].Name != "b" {
		t.Fatalf("got %+v", ps)
	}
	revs := Revs(ps)
	if len(revs) != 2 || revs["a"] != ps[0].Rev || revs["b"] != ps[1].Rev {
		t.Fatalf("revs = %v", revs)
	}

	_, err = LoadDir(filepath.Join(dir, "missing"))
	if err == nil || !strings.Contains(err.Error(), "personas.example") || !strings.Contains(err.Error(), "personas_dir") {
		t.Fatalf("err = %v", err)
	}
}

func TestExamplesLoad(t *testing.T) {
	ps, err := LoadDir("../../personas.example")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Context{"conventions": ContextRepo, "security": ContextRepo, "slop": ContextDiff}
	if len(ps) != len(want) {
		t.Fatalf("got %d personas", len(ps))
	}
	for _, p := range ps {
		if want[p.Name] != p.Context || p.Description == "" || p.Body == "" {
			t.Errorf("%s: %+v", p.Name, p)
		}
	}
}
