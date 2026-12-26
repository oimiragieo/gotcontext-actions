package runner

import (
	"archive/tar"
	"io"
	"testing"

	git "github.com/go-git/go-git/v5"
	"github.com/stretchr/testify/require"
)

func TestActionCache(t *testing.T) {
	_, repo := localActionRepo(t)
	cache := GoGitActionCache{Path: t.TempDir()}
	r, err := git.PlainOpen(repo)
	require.NoError(t, err)
	head, err := r.Head()
	require.NoError(t, err)
	want := head.Hash().String()
	_, err = r.CreateTag("v1", head.Hash(), nil)
	require.NoError(t, err)
	for _, ref := range []string{"main", "refs/heads/main", "HEAD", "v1", want} {
		t.Run(ref, func(t *testing.T) {
			ctx := t.Context()
			sha, err := cache.Fetch(ctx, "fixture", repo, ref, "")
			require.NoError(t, err)
			require.Equal(t, want, sha)
			stream, err := cache.GetTarArchive(ctx, "fixture", sha, "js")
			require.NoError(t, err)
			defer stream.Close()
			tr := tar.NewReader(stream)
			h, err := tr.Next()
			require.NoError(t, err)
			require.Equal(t, "file", h.Name)
			body, err := io.ReadAll(tr)
			require.NoError(t, err)
			require.Equal(t, "one", string(body))
			_, err = tr.Next()
			require.ErrorIs(t, err, io.EOF)
		})
	}
}

func TestActionCacheFailures(t *testing.T) {
	_, repo := localActionRepo(t)
	cache := GoGitActionCache{Path: t.TempDir()}
	for _, ref := range []string{"main", "refs/heads/main", "HEAD", "de984ca37e4df4cb9fd9256435a3b82c4a2662b1"} {
		t.Run("missing-repo/"+ref, func(t *testing.T) {
			_, err := cache.Fetch(t.Context(), "missing", repo+"-missing", ref, "")
			require.Error(t, err)
		})
	}
	for _, ref := range []string{"missing", "refs/heads/missing", "de984ca37e4df4cb9fd9256435a3b82c4a2662b2"} {
		t.Run("missing-ref/"+ref, func(t *testing.T) {
			_, err := cache.Fetch(t.Context(), "fixture", repo, ref, "")
			require.Error(t, err)
		})
	}
}
