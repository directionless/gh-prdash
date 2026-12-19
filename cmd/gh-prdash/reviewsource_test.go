package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/directionless/gh-prdash/pkg/gitx"
	"github.com/directionless/gh-prdash/pkg/reviews"
)

func gitEnv(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")
}

// remoteWith returns a bare remote holding files at the given store paths.
func remoteWith(t *testing.T, files map[string][]byte) string {
	t.Helper()
	gitEnv(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	if _, err := gitx.Run(t.Context(), "", "init", "--bare", remote); err != nil {
		t.Fatal(err)
	}
	w := gitx.Store{Dir: filepath.Join(t.TempDir(), "writer"), URL: remote}
	if err := w.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for rel, data := range files {
		if err := w.Commit(t.Context(), rel, data, "add "+rel); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Push(t.Context()); err != nil {
		t.Fatal(err)
	}
	return remote
}

func TestStoreSourceLoad(t *testing.T) {
	key := reviews.PRKey{Host: "github.com", Owner: "o", Repo: "r", Number: 1}
	rv := reviews.Review{Engine: "claude", Persona: "security", HeadSHA: "abcdef0123", Verdict: reviews.Green, CreatedAt: time.Unix(1, 0).UTC()}
	remote := remoteWith(t, map[string][]byte{
		reviews.Path(key, rv.Engine, rv.Persona, rv.HeadSHA): rv.Marshal(),
		reviews.Path(key, "claude", "broken", rv.HeadSHA):    []byte("not a review\n"),
	})
	src := storeSource{
		store:       gitx.Store{Dir: filepath.Join(t.TempDir(), "store"), URL: remote},
		personasDir: filepath.Join(t.TempDir(), "missing"),
	}
	byPR, revs, err := src.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := byPR[key]; len(got) != 1 || got[0].Persona != "security" {
		t.Fatalf("reviews = %+v", byPR)
	}
	if len(revs) != 0 {
		t.Fatalf("revs = %v", revs)
	}
}

func TestStoreSourceSyncError(t *testing.T) {
	gitEnv(t)
	src := storeSource{store: gitx.Store{Dir: filepath.Join(t.TempDir(), "store"), URL: filepath.Join(t.TempDir(), "nope.git")}}
	if _, _, err := src.Load(t.Context()); err == nil {
		t.Fatal("want a sync error")
	}
}

func TestStoreSourceBusy(t *testing.T) {
	gitEnv(t)
	st := gitx.Store{Dir: filepath.Join(t.TempDir(), "store"), URL: filepath.Join(t.TempDir(), "unused.git")}
	unlock, err := st.Lock(t.Context(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, _, err := (storeSource{store: st}).Load(t.Context()); !errors.Is(err, gitx.ErrBusy) {
		t.Fatalf("err %v, want store busy", err)
	}
}
