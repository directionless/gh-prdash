package github

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestTokenPrefersEnv(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "no-gh")
	got, err := Token(t.Context(), env(map[string]string{"GH_TOKEN": "a", "GITHUB_TOKEN": "b"}), missing)
	if err != nil || got != "a" {
		t.Fatalf("got %q, %v; want a", got, err)
	}
	got, err = Token(t.Context(), env(map[string]string{"GITHUB_TOKEN": "b"}), missing)
	if err != nil || got != "b" {
		t.Fatalf("got %q, %v; want b", got, err)
	}
}

func writeScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTokenFromGh(t *testing.T) {
	gh := writeScript(t, `[ "$1 $2 $3 $4" = "auth token --hostname github.com" ] || exit 2
echo "  tok123  "`)
	got, err := Token(t.Context(), env(nil), gh)
	if err != nil || got != "tok123" {
		t.Fatalf("got %q, %v; want tok123", got, err)
	}
}

func TestTokenMissing(t *testing.T) {
	gh := writeScript(t, "exit 1")
	_, err := Token(t.Context(), env(nil), gh)
	if err == nil || !strings.Contains(err.Error(), "gh auth login") {
		t.Fatalf("err = %v; want mention of gh auth login", err)
	}
}
