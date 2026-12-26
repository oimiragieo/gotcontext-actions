package cloud

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// On Linux, build ./cmd/gotcontext-actions and set GCA_TEST_LINUX_CLI to
// its absolute path. The uploaded CLI runs the fixture via a host shell.
func TestLinuxCLILoopback(t *testing.T) {
	runner := os.Getenv("GCA_TEST_LINUX_CLI")
	if runner == "" {
		t.Skip("set GCA_TEST_LINUX_CLI to a Linux build of gotcontext-actions")
	}
	require.True(t, filepath.IsAbs(runner))
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	t.Setenv("GH_CONFIG_DIR", home)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(home, "unused.sock"))

	repo := t.TempDir()
	workflows := filepath.Join(repo, ".github", "workflows")
	require.NoError(t, os.MkdirAll(workflows, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(repo, "input.txt"), []byte("from-upload\n"), 0600))
	// A host step without checkout has an empty workspace. Use the uploaded
	// repository and the machine's artifact directory directly, without a
	// checkout action or an HTTP upload server.
	const workflow = `name: smoke
on: [push]
jobs:
  check:
    runs-on: ubuntu-latest
    steps:
      - shell: sh
        run: |
          read -r text < "$MACHINE/repo/input.txt"
          echo "loopback-$text"
          mkdir -p "$MACHINE/artifacts/$GITHUB_RUN_ID/result"
          echo "$text" > "$MACHINE/artifacts/$GITHUB_RUN_ID/result/out.txt"
`
	require.NoError(t, os.WriteFile(filepath.Join(workflows, "smoke.yml"), []byte(workflow), 0600))
	p := &fakeProvider{t: t, root: filepath.Join(t.TempDir(), "machine")}
	artifacts := t.TempDir()
	var out syncBuffer
	err := Run(t.Context(), Options{
		Provider:    p,
		Machine:     Machine{MaxDuration: 2 * time.Minute},
		Workdir:     repo,
		RunnerPath:  runner,
		ArtifactDir: artifacts,
		RunID:       "42",
		Args: []string{
			"--directory=repo", "--workflows=.github/workflows",
			"--platform=ubuntu-latest=-self-hosted", "--container-daemon-socket=-",
			"--no-cache-server", "--no-artifact-server", "--env=GITHUB_RUN_ID=42",
			"--env=MACHINE=" + p.root,
			"--env=GITHUB_REPOSITORY=fixture/workflow", "--env=GITHUB_REF=refs/heads/main", "--env=SHA_REF=fixture",
			"--", "push",
		},
		Stdout: &out, Stderr: &out,
	})
	require.Len(t, p.created, 1)
	require.Equal(t, p.created, p.deleted)
	require.NoErrorf(t, err, "%s", out.buf)
	require.Contains(t, string(out.buf), "loopback-from-upload")
	data, err := os.ReadFile(filepath.Join(artifacts, "42", "result", "out.txt"))
	require.NoError(t, err)
	require.Equal(t, "from-upload\n", string(data))
}
