// Package review builds prompts and runs reviews of one pull request.
package review

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

const defaultHost = "github.com"

var shortRE = regexp.MustCompile(`^([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)$`)

// ParseTarget accepts a PR URL, owner/repo#N, or N (only with exactly one
// configured repo). The repo must be one of repos.
func ParseTarget(s string, repos []config.Repo) (reviews.PRKey, error) {
	s = strings.TrimSpace(s)
	var k reviews.PRKey
	switch {
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil {
			return k, fmt.Errorf("parse PR URL %q: %w", s, err)
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if u.Hostname() == "" || len(parts) < 4 || parts[2] != "pull" {
			return k, fmt.Errorf("%q is not a pull request URL", s)
		}
		n, err := strconv.Atoi(parts[3])
		if err != nil || n <= 0 {
			return k, fmt.Errorf("%q has no valid pull request number", s)
		}
		k = reviews.PRKey{Host: u.Hostname(), Owner: parts[0], Repo: parts[1], Number: n}
	case shortRE.MatchString(s):
		m := shortRE.FindStringSubmatch(s)
		n, err := strconv.Atoi(m[3])
		if err != nil || n <= 0 {
			return k, fmt.Errorf("%q has no valid pull request number", s)
		}
		k = reviews.PRKey{Host: defaultHost, Owner: m[1], Repo: m[2], Number: n}
	default:
		n, err := strconv.Atoi(s)
		if err != nil || n <= 0 {
			return k, fmt.Errorf("%q is not a PR URL, owner/repo#N or a number", s)
		}
		if len(repos) != 1 {
			return k, fmt.Errorf("a bare PR number needs exactly one configured repo (have %d); use owner/repo#%d", len(repos), n)
		}
		k = reviews.PRKey{Host: defaultHost, Owner: repos[0].Owner, Repo: repos[0].Name, Number: n}
	}
	for _, r := range repos {
		if r.Owner == k.Owner && r.Name == k.Repo && k.Host == defaultHost {
			return k, nil
		}
	}
	return reviews.PRKey{}, fmt.Errorf("%s/%s on %s is not a configured repo", k.Owner, k.Repo, k.Host)
}
