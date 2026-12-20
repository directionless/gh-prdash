package interactive

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// Output describes what a session left in its out directory.
type Output struct {
	Dir         string
	Branches    []BranchPatches // sorted by name
	Uncommitted bool            // out/uncommitted.diff is a regular file
	Removed     []string        // non-regular entries deleted, names cleaned
}

// BranchPatches is one branch's directory of exported patches.
type BranchPatches struct {
	Name    string
	Patches int
}

// ListOut inspects dir, which an untrusted container wrote. It treats the
// contents strictly as data: it never follows links, never opens a file,
// and removes (the entry itself, not its target) anything that is not a
// regular file or a directory, plus any directory below the first level.
// Only dir and its immediate subdirectories are looked at. A regular file
// at the top level other than uncommitted.diff is ignored.
func ListOut(dir string) (Output, error) {
	o := Output{Dir: dir}
	top, err := os.ReadDir(dir)
	if err != nil {
		return o, err
	}
	remove := func(rel string) error {
		name := reviews.StripControl(rel)
		o.Removed = append(o.Removed, name)
		p := filepath.Join(dir, rel)
		err := os.RemoveAll(p)
		if err != nil {
			// A mode-000 directory can't be emptied; open it up (only
			// ever a real directory, since chmod follows links) and retry.
			if fi, lerr := os.Lstat(p); lerr == nil && fi.IsDir() {
				if os.Chmod(p, 0o700) == nil {
					err = os.RemoveAll(p)
				}
			}
		}
		if err != nil {
			return removeError(name, err)
		}
		return nil
	}
	for _, e := range top {
		name := e.Name()
		switch {
		case e.Type().IsRegular():
			if name == "uncommitted.diff" {
				o.Uncommitted = true
			}
		case e.IsDir() && name != "uncommitted.diff" && safeBranchName(name):
			sub, err := os.ReadDir(filepath.Join(dir, name))
			if err != nil {
				// Unreadable (for example mode 000): drop it.
				if err := remove(name); err != nil {
					return o, err
				}
				continue
			}
			n := 0
			for _, s := range sub {
				switch {
				case s.Type().IsRegular():
					if strings.HasSuffix(s.Name(), ".patch") {
						n++
					}
				default: // links, devices, sockets, and nested directories
					if err := remove(filepath.Join(name, s.Name())); err != nil {
						return o, err
					}
				}
			}
			if n > 0 {
				o.Branches = append(o.Branches, BranchPatches{Name: name, Patches: n})
			}
		default: // links, devices, odd directory names (including a directory named uncommitted.diff)
			if err := remove(name); err != nil {
				return o, err
			}
		}
	}
	sort.Slice(o.Branches, func(i, j int) bool { return o.Branches[i].Name < o.Branches[j].Name })
	return o, nil
}

// removeError reports a failed removal by the cleaned name only. The os
// error's path can be a nested name the container chose, control
// characters and all, so only its errno is kept.
func removeError(name string, err error) error {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return fmt.Errorf("could not remove %s: %s", name, errno.Error())
	}
	return fmt.Errorf("could not remove %s", name)
}

func plural(n int) string {
	if n == 1 {
		return "1 patch"
	}
	return fmt.Sprintf("%d patches", n)
}

// PrintInstructions says what the session produced and how to apply it.
func PrintInstructions(w io.Writer, o Output, meta github.PRMeta) {
	if len(o.Removed) > 0 {
		fmt.Fprintf(w, "interactive: warning: removed unexpected entries from %s:\n", o.Dir)
		for _, r := range o.Removed {
			fmt.Fprintf(w, "  %s\n", r)
		}
	}
	if len(o.Branches) == 0 {
		if !o.Uncommitted {
			fmt.Fprintln(w, "interactive: the session produced no changes")
			fmt.Fprintf(w, "%s holds a copy of the PR's diff and private reviews; delete it when you're done:\n  rm -rf %s\n",
				filepath.Dir(o.Dir), shellQuote(filepath.Dir(o.Dir)))
			return
		}
		fmt.Fprintf(w, "interactive: no patches, but uncommitted changes are in %s\n", o.Dir)
		fmt.Fprintf(w, "Apply them in your own clone with:\n  git apply %s\n", shellQuote(filepath.Join(o.Dir, "uncommitted.diff")))
		return
	}
	fmt.Fprintf(w, "interactive: patches in %s\n", o.Dir)
	width := 0
	for _, b := range o.Branches {
		width = max(width, len(b.Name)+1)
	}
	for _, b := range o.Branches {
		fmt.Fprintf(w, "  %-*s  %s\n", width, b.Name+"/", plural(b.Patches))
	}
	fmt.Fprintf(w, "Apply a branch's patches in your own clone, onto the branch it came from\n")
	fmt.Fprintf(w, "(%s/ onto origin/%s; pr/ onto the PR's branch):\n", sanitizeRef(meta.BaseRef), meta.BaseRef)
	reset := "git rebase --exec 'git commit --amend --no-edit --reset-author'"
	for _, b := range o.Branches {
		pdir := shellQuote(filepath.Join(o.Dir, b.Name))
		switch {
		case b.Name == "pr":
			fmt.Fprintf(w, "%s/ (the PR's branch):\n", b.Name)
			fmt.Fprintf(w, "  gh pr checkout %d\n", meta.Number)
			fmt.Fprintf(w, "  git am %s/*.patch\n", pdir)
			fmt.Fprintf(w, "  %s HEAD~%d\n", reset, b.Patches)
		case meta.BaseRef != "" && b.Name == sanitizeRef(meta.BaseRef):
			base := shellQuote("origin/" + meta.BaseRef)
			fmt.Fprintf(w, "%s/ (the PR's base branch):\n", b.Name)
			fmt.Fprintf(w, "  git switch -c interactive-%d %s\n", meta.Number, base)
			fmt.Fprintf(w, "  git am %s/*.patch\n", pdir)
			fmt.Fprintf(w, "  %s %s\n", reset, base)
		default:
			fmt.Fprintf(w, "%s/ is a branch the agent made; apply it onto whichever branch it was started from (the base or the PR's branch):\n", b.Name)
			fmt.Fprintf(w, "  git am %s/*.patch\n", pdir)
		}
	}
	fmt.Fprintln(w, "then push and open a PR as usual.")
	if o.Uncommitted {
		fmt.Fprintf(w, "Uncommitted changes are also in %s (git apply).\n", shellQuote(filepath.Join(o.Dir, "uncommitted.diff")))
	}
}

// sanitizeRef mirrors the export wrapper: anything outside [A-Za-z0-9._-]
// becomes an underscore.
func sanitizeRef(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '_'
	}, s)
}

// safeBranchName reports whether name is what the export wrapper produces:
// only [A-Za-z0-9._-], and not "." or "..".
func safeBranchName(name string) bool {
	return name != "" && name != "." && name != ".." && sanitizeRef(name) == name
}

// shellQuote single-quotes s for a POSIX shell.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._/-+@:=,") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
