package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/index"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/require"
)

// Stage raw Git blobs so even Windows stores POSIX link targets verbatim.
func fixtureCommit(t *testing.T, dir string, files, links map[string]string) string {
	t.Helper()
	repo, err := git.PlainInitWithOptions(dir, &git.PlainInitOptions{
		InitOptions: git.InitOptions{DefaultBranch: plumbing.Main},
	})
	if errors.Is(err, git.ErrRepositoryAlreadyExists) {
		repo, err = git.PlainOpen(dir)
	}
	require.NoError(t, err)
	tree, err := repo.Worktree()
	require.NoError(t, err)
	idx := &index.Index{Version: 2}
	stage := func(name, data string, mode filemode.FileMode) {
		t.Helper()
		var blob plumbing.MemoryObject
		blob.SetType(plumbing.BlobObject)
		_, err := blob.Write([]byte(data))
		require.NoError(t, err)
		entry := idx.Add(name)
		entry.Mode = mode
		entry.Hash, err = repo.Storer.SetEncodedObject(&blob)
		require.NoError(t, err)
	}
	for name, data := range files {
		stage(name, data, filemode.Regular)
	}
	for name, target := range links {
		stage(name, target, filemode.Symlink)
	}
	require.NoError(t, repo.Storer.SetIndex(idx))
	sha, err := tree.Commit("fixture", &git.CommitOptions{
		Author: &object.Signature{Name: "Fixture", Email: "fixture@example.invalid", When: time.Unix(1, 0)},
	})
	require.NoError(t, err)
	return sha.String()
}

func TestActionArchiveDirectoryLinks(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "config"))
	cache := GoGitActionCache{Path: t.TempDir()}
	dir := filepath.Join(cache.Path, "fixture.git")
	sha := fixtureCommit(t, dir, map[string]string{"lib/nested/file": "payload"}, map[string]string{
		"lib/nested/link": "file",
		"action/alias":    "../lib",
		"bad/loop":        "loop",
	})
	read := func(prefix string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		stream, err := cache.GetTarArchive(ctx, "fixture", sha, prefix)
		require.NoError(t, err)
		defer stream.Close()
		return io.ReadAll(stream)
	}
	buf, err := read("action")
	require.NoError(t, err)
	tr := tar.NewReader(bytes.NewReader(buf))
	for _, name := range []string{"alias/nested/file", "alias/nested/link"} {
		h, err := tr.Next()
		require.NoError(t, err)
		require.Equal(t, name, h.Name)
		b, err := io.ReadAll(tr)
		require.NoError(t, err)
		require.Equal(t, "payload", string(b))
	}
	require.True(t, bytes.HasSuffix(buf, make([]byte, 1024)))
	_, err = read("bad")
	require.ErrorContains(t, err, "symlink")
}
