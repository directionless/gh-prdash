package interactive

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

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
		o.Removed = append(o.Removed, reviews.StripControl(rel))
		return os.RemoveAll(filepath.Join(dir, rel))
	}
	for _, e := range top {
		name := e.Name()
		switch {
		case e.Type().IsRegular():
			if name == "uncommitted.diff" {
				o.Uncommitted = true
			}
		case e.IsDir():
			sub, err := os.ReadDir(filepath.Join(dir, name))
			if err != nil {
				return o, err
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
				o.Branches = append(o.Branches, BranchPatches{Name: reviews.StripControl(name), Patches: n})
			}
		default:
			if err := remove(name); err != nil {
				return o, err
			}
		}
	}
	sort.Slice(o.Branches, func(i, j int) bool { return o.Branches[i].Name < o.Branches[j].Name })
	return o, nil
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
			return
		}
		fmt.Fprintf(w, "interactive: no patches, but uncommitted changes are in %s\n", o.Dir)
		fmt.Fprintf(w, "Apply them in your own clone with:\n  git apply %s\n", filepath.Join(o.Dir, "uncommitted.diff"))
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
	// Example on the branch that matches the PR's base, else the first.
	ex := o.Branches[0].Name
	base := "origin/" + ex
	for _, b := range o.Branches {
		if meta.BaseRef != "" && b.Name == sanitizeRef(meta.BaseRef) {
			ex, base = b.Name, "origin/"+meta.BaseRef
			break
		}
	}
	fmt.Fprintf(w, "Apply a branch's patches in your own clone, onto the branch it came from\n")
	fmt.Fprintf(w, "(%s/ onto %s; pr/ onto the PR's branch):\n", ex, base)
	fmt.Fprintf(w, "  git switch -c interactive-%d %s\n", meta.Number, base)
	fmt.Fprintf(w, "  git am %s/*.patch\n", filepath.Join(o.Dir, ex))
	fmt.Fprintf(w, "  git rebase --exec 'git commit --amend --no-edit --reset-author' %s\n", base)
	fmt.Fprintln(w, "then push and open a PR as usual.")
	if o.Uncommitted {
		fmt.Fprintf(w, "Uncommitted changes are also in %s (git apply).\n", filepath.Join(o.Dir, "uncommitted.diff"))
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
