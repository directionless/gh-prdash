// Package interactive runs an interactive claude or codex session in a
// container, with the PR and its stored reviews mounted read-only.
package interactive

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/directionless/gh-prdash/pkg/github"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

// WriteContext writes the session's read-only context into dir: pr.md,
// diff.patch and reviews/<engine>.<persona>.<sha8>.md. The container user
// must be able to read everything, so files are 0o644 and dirs 0o755.
// The PR's title and body are untrusted and are written as data.
func WriteContext(dir string, key reviews.PRKey, meta github.PRMeta, diff string, revs []reviews.Review) error {
	if err := os.MkdirAll(filepath.Join(dir, "reviews"), 0o755); err != nil {
		return err
	}
	// MkdirAll is subject to the umask; make the modes exact.
	for _, d := range []string{dir, filepath.Join(dir, "reviews")} {
		if err := os.Chmod(d, 0o755); err != nil {
			return err
		}
	}
	if err := writeFile(filepath.Join(dir, "pr.md"), []byte(prMarkdown(meta))); err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "diff.patch"), []byte(diff)); err != nil {
		return err
	}
	for _, r := range revs {
		name := path.Base(reviews.Path(key, r.Engine, r.Persona, r.HeadSHA))
		if err := writeFile(filepath.Join(dir, "reviews", name), r.Marshal()); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(p string, data []byte) error {
	// The container user must read it; the content is not secret.
	if err := os.WriteFile(p, data, 0o644); err != nil { //nolint:gosec // G306: world-readable on purpose
		return err
	}
	return os.Chmod(p, 0o644)
}

func prMarkdown(meta github.PRMeta) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\nRepository: %s\nNumber: %d\nAuthor: %s\nBase: %s\nHead SHA: %s\nState: %s\nURL: %s\n\n## Description\n\n%s\n",
		meta.Title, meta.Repo, meta.Number, meta.Author, meta.BaseRef, meta.HeadSHA, meta.State, meta.URL, meta.Body)
	return b.String()
}
