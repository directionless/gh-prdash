package reviews

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
)

// PRKey identifies a pull request in the store.
type PRKey struct {
	Host, Owner, Repo string
	Number            int
}

// Dir is the PR's directory relative to the store root.
func (k PRKey) Dir() string {
	return path.Join("reviews", k.Host, k.Owner, k.Repo, strconv.Itoa(k.Number))
}

// Path is the review file's path relative to the store root:
// <Dir>/<engine>.<persona>.<sha[:8]>.md. Names never contain ".", so the
// name splits one way only.
func Path(k PRKey, engine, persona, headSHA string) string {
	short := headSHA
	if len(short) > 8 {
		short = short[:8]
	}
	return path.Join(k.Dir(), engine+"."+persona+"."+short+".md")
}

// ReadTree reads every review file under root/reviews. A file that fails to
// parse is skipped and reported in errs; it never aborts the read.
func ReadTree(root string) (map[PRKey][]Review, []error) {
	out := map[PRKey][]Review{}
	var errs []error
	rt, err := os.OpenRoot(root)
	if err != nil {
		return out, []error{err}
	}
	defer func() { _ = rt.Close() }()
	_ = fs.WalkDir(rt.FS(), "reviews", func(rel string, d fs.DirEntry, err error) error {
		if err != nil {
			if !(rel == "reviews" && os.IsNotExist(err)) {
				errs = append(errs, err)
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		parts := strings.Split(rel, "/")
		if len(parts) != 6 {
			errs = append(errs, fmt.Errorf("%s: unexpected path depth", rel))
			return nil
		}
		n, err := strconv.Atoi(parts[4])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: bad PR number: %w", rel, err))
			return nil
		}
		data, err := rt.ReadFile(rel)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			return nil
		}
		r, err := Parse(data)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", rel, err))
			return nil
		}
		k := PRKey{Host: parts[1], Owner: parts[2], Repo: parts[3], Number: n}
		out[k] = append(out[k], r)
		return nil
	})
	return out, errs
}
