package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Write git objects directly to exercise real symlinks without requiring
// permission to create working tree links on the host.
func fixtureGit(t *testing.T, dir, input string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func fixtureEntry(t *testing.T, dir, mode, name, content string) {
	t.Helper()
	blob := fixtureGit(t, dir, content, "hash-object", "-w", "--stdin")
	fixtureGit(t, dir, "", "update-index", "--add", "--cacheinfo", mode, blob, name)
}

func TestActionArchiveDirectoryLinks(t *testing.T) {
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "config"))
	cache := GoGitActionCache{Path: t.TempDir()}
	dir := filepath.Join(cache.Path, "fixture.git")
	fixtureGit(t, cache.Path, "", "init", "--initial-branch=main", dir)
	fixtureEntry(t, dir, "100644", "lib/nested/file", "payload")
	fixtureEntry(t, dir, "120000", "lib/nested/link", "file")
	fixtureEntry(t, dir, "120000", "action/alias", "../lib")
	fixtureEntry(t, dir, "120000", "bad/loop", "loop")
	fixtureGit(t, dir, "", "commit", "-m", "fixture")
	sha := fixtureGit(t, dir, "", "rev-parse", "HEAD")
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
