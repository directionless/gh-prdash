package github

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// Token returns a GitHub token from GH_TOKEN, then GITHUB_TOKEN, then
// `gh auth token --hostname github.com` run from ghPath.
func Token(ctx context.Context, getenv func(string) string, ghPath string) (string, error) {
	for _, k := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v, nil
		}
	}
	out, err := exec.CommandContext(ctx, ghPath, "auth", "token", "--hostname", "github.com").Output()
	tok := strings.TrimSpace(string(out))
	if err != nil || tok == "" {
		cause := errors.New("gh printed no token")
		if err != nil {
			cause = err
		}
		return "", fmt.Errorf("no GitHub token: set GH_TOKEN or GITHUB_TOKEN, or run `gh auth login` (%w)", cause)
	}
	return tok, nil
}
