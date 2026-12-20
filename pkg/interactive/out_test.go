package interactive

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/directionless/gh-prdash/pkg/github"
)

func touchFile(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestListOut(t *testing.T) {
	d := t.TempDir()
	touchFile(t, filepath.Join(d, "master", "0001-a.patch"))
	touchFile(t, filepath.Join(d, "master", "0002-b.patch"))
	touchFile(t, filepath.Join(d, "master", "notes.txt"))
	touchFile(t, filepath.Join(d, "pr", "0001-c.patch"))
	touchFile(t, filepath.Join(d, "uncommitted.diff"))
	touchFile(t, filepath.Join(d, "stray.txt"))
	o, err := ListOut(d)
	if err != nil {
		t.Fatal(err)
	}
	want := []BranchPatches{{"master", 2}, {"pr", 1}}
	if !reflect.DeepEqual(o.Branches, want) || !o.Uncommitted || len(o.Removed) != 0 || o.Dir != d {
		t.Fatalf("got %+v", o)
	}
	if _, err := os.Stat(filepath.Join(d, "stray.txt")); err != nil {
		t.Fatal("stray top-level file must be left alone")
	}
}

func TestListOutRemovesLinks(t *testing.T) {
	d := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	touchFile(t, outside)
	out := filepath.Join(d, "out")
	touchFile(t, filepath.Join(out, "master", "deep", "x.patch"))
	if err := os.Symlink(outside, filepath.Join(out, "master", "evil.patch")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(out, "link")); err != nil {
		t.Fatal(err)
	}
	o, err := ListOut(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Removed) != 3 || len(o.Branches) != 0 {
		t.Fatalf("got %+v", o)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("link target must survive")
	}
	for _, p := range []string{"link", "master/evil.patch", "master/deep"} {
		if _, err := os.Lstat(filepath.Join(out, p)); err == nil {
			t.Errorf("%s not removed", p)
		}
	}
}

func TestListOutUncommittedSymlink(t *testing.T) {
	d := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	touchFile(t, outside)
	if err := os.Symlink(outside, filepath.Join(d, "uncommitted.diff")); err != nil {
		t.Fatal(err)
	}
	o, err := ListOut(d)
	if err != nil {
		t.Fatal(err)
	}
	if o.Uncommitted || len(o.Removed) != 1 {
		t.Fatalf("got %+v", o)
	}
}

func TestListOutControlChars(t *testing.T) {
	d := t.TempDir()
	touchFile(t, filepath.Join(d, "pr\x1b[31m", "0001-a.patch"))
	o, err := ListOut(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Branches) != 0 || len(o.Removed) != 1 || strings.ContainsRune(o.Removed[0], 0x1b) {
		t.Fatalf("got %+v", o)
	}
}

func TestListOutRemovesUnsafeNames(t *testing.T) {
	d := t.TempDir()
	touchFile(t, filepath.Join(d, "x;rm -rf ~", "0001-a.patch"))
	touchFile(t, filepath.Join(d, "$(cmd)", "0001-a.patch"))
	touchFile(t, filepath.Join(d, "master", "0001-a.patch"))
	o, err := ListOut(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Removed) != 2 || !reflect.DeepEqual(o.Branches, []BranchPatches{{"master", 1}}) {
		t.Fatalf("got %+v", o)
	}
	var b bytes.Buffer
	PrintInstructions(&b, o, github.PRMeta{Number: 1, BaseRef: "master"})
	for _, l := range strings.Split(b.String(), "\n") {
		if strings.HasPrefix(l, "  git ") && (strings.Contains(l, "rm -rf") || strings.Contains(l, "$(")) {
			t.Errorf("command line has untrusted name: %q", l)
		}
	}
}

func TestListOutUnreadableAndDirUncommitted(t *testing.T) {
	d := t.TempDir()
	touchFile(t, filepath.Join(d, "locked", "0001-a.patch"))
	if err := os.Chmod(filepath.Join(d, "locked"), 0); err != nil {
		t.Fatal(err)
	}
	touchFile(t, filepath.Join(d, "uncommitted.diff", "0001-a.patch"))
	o, err := ListOut(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Removed) != 2 || len(o.Branches) != 0 || o.Uncommitted {
		t.Fatalf("got %+v", o)
	}
}

// A removal that fails must not carry the container's nested names, with
// their control characters, into the error.
func TestListOutRemoveErrorIsClean(t *testing.T) {
	d := t.TempDir()
	leaf := filepath.Join(d, "bad!", "a", "leaf\x1b]52;c;QUJD\x07")
	touchFile(t, leaf)
	locked := filepath.Join(d, "bad!", "a")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	_, err := ListOut(d)
	if err == nil {
		t.Skip("removal succeeded (running as root?)")
	}
	if strings.ContainsAny(err.Error(), "\x1b\x07") || strings.Contains(err.Error(), "leaf") {
		t.Errorf("err = %q", err)
	}
	if !strings.Contains(err.Error(), "bad!") {
		t.Errorf("err = %q, want the top-level name", err)
	}
}

func TestPrintInstructionsPROnly(t *testing.T) {
	var b bytes.Buffer
	PrintInstructions(&b, Output{Dir: "/o", Branches: []BranchPatches{{"pr", 1}}}, github.PRMeta{Number: 42, BaseRef: "master"})
	s := b.String()
	if !strings.Contains(s, "gh pr checkout 42") || !strings.Contains(s, "git am /o/pr/*.patch") {
		t.Errorf("got:\n%s", s)
	}
	if strings.Contains(s, "origin/pr") {
		t.Errorf("origin/pr printed:\n%s", s)
	}
}

func TestPrintInstructionsQuotesDir(t *testing.T) {
	var b bytes.Buffer
	PrintInstructions(&b, Output{Dir: "/tmp/a b'c", Branches: []BranchPatches{{"master", 1}}}, github.PRMeta{Number: 1, BaseRef: "master"})
	if !strings.Contains(b.String(), `git am '/tmp/a b'\''c/master'/*.patch`) {
		t.Errorf("got:\n%s", b.String())
	}
}

func TestPrintInstructionsOwnIdentity(t *testing.T) {
	var b bytes.Buffer
	PrintInstructions(&b, Output{Dir: "/o", Branches: []BranchPatches{{"master", 1}, {"pr", 1}}}, github.PRMeta{Number: 1, BaseRef: "master"})
	if strings.Contains(b.String(), "reset-author") {
		t.Errorf("commits are the user's own, but the output rewrites them:\n%s", b.String())
	}
}

func TestPrintInstructions(t *testing.T) {
	meta := github.PRMeta{Repo: "o/r", Number: 42, BaseRef: "master"}
	var b bytes.Buffer
	PrintInstructions(&b, Output{Dir: "/tmp/x/out", Branches: []BranchPatches{{"master", 2}, {"pr", 1}}, Removed: []string{"link"}, ResetAuthor: true}, meta)
	s := b.String()
	for _, w := range []string{
		"/tmp/x/out", "master/  2 patches", "pr/      1 patch\n",
		"git switch -c interactive-42 origin/master",
		"git am /tmp/x/out/master/*.patch",
		"git rebase --exec 'git commit --amend --no-edit --reset-author' origin/master",
		"master/ onto origin/master", "pr/ onto the PR's branch",
		"warning", "link",
	} {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q in:\n%s", w, s)
		}
	}

	b.Reset()
	PrintInstructions(&b, Output{Dir: "/o", Uncommitted: true}, meta)
	s = b.String()
	if !strings.Contains(s, "no patches") || !strings.Contains(s, "git apply /o/uncommitted.diff") {
		t.Errorf("got:\n%s", s)
	}

	b.Reset()
	PrintInstructions(&b, Output{Dir: "/tmp/prdash-interactive-1/out"}, meta)
	if !strings.Contains(b.String(), "no changes") || strings.Contains(b.String(), "rm -rf") {
		t.Errorf("got:\n%s", b.String())
	}
}
