package review

import (
	"testing"

	"github.com/directionless/gh-prdash/pkg/config"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

func TestParseTarget(t *testing.T) {
	one := []config.Repo{{Owner: "osquery", Name: "osquery"}}
	two := append([]config.Repo{{Owner: "a", Name: "b"}}, one...)
	want := reviews.PRKey{Host: "github.com", Owner: "osquery", Repo: "osquery", Number: 9438}
	ok := []struct {
		in    string
		repos []config.Repo
	}{
		{"https://github.com/osquery/osquery/pull/9438", one},
		{"osquery/osquery#9438", two},
		{"9438", one},
	}
	for _, c := range ok {
		got, err := ParseTarget(c.in, c.repos)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v", c.in, got, err)
		}
	}
	bad := []struct {
		in    string
		repos []config.Repo
	}{
		{"9438", two},
		{"9438", nil},
		{"x/y#1", one},
		{"https://example.com/a/b/pull/1", []config.Repo{{Owner: "a", Name: "b"}}},
		{"https://github.com/osquery/osquery/issues/1", one},
		{"nonsense", one},
		{"0", one},
	}
	for _, c := range bad {
		if _, err := ParseTarget(c.in, c.repos); err == nil {
			t.Errorf("%q: want error", c.in)
		}
	}
}
