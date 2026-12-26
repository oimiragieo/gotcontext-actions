package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestWatchReloadsSelectedProject(t *testing.T) {
	if testing.Short() {
		t.Skip("executes two real host jobs")
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("host integration needs Node.js")
	}
	t.Chdir(t.TempDir())
	t.Setenv("DOCKER_HOST", os.Getenv("DOCKER_HOST"))
	dir := t.TempDir()
	report := filepath.Join(t.TempDir(), "runs")
	source := filepath.Join(dir, "test.yml")
	next := filepath.Join(t.TempDir(), "next.yml")
	workflow := func(label string) []byte {
		return []byte(fmt.Sprintf(`on: push
jobs:
  run:
    runs-on: self-hosted
    steps:
      - shell: node {0}
        run: |
          const fs = require("fs")
          const label = "%s"
          fs.appendFileSync(process.env.REPORT, label + " " + process.env.GITHUB_RUN_ID + "\n")
          fs.writeFileSync(process.env.SOURCE, label === "first" ? fs.readFileSync(process.env.NEXT) : "on: [")
`, label))
	}
	require.NoError(t, os.WriteFile(source, workflow("first"), 0o600))
	require.NoError(t, os.WriteFile(next, workflow("second"), 0o600))
	cmd, input := cloudCommand(t, "--watch", "-C", dir, "-W", "test.yml", "-P", "self-hosted=-self-hosted",
		"--container-daemon-socket=-", "--action-cache-path", t.TempDir(), "--no-artifact-server", "--no-cache-server",
		"--secret=GITHUB_TOKEN=", "--env=SOURCE="+source, "--env=NEXT="+next, "--env=REPORT="+report)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	err := newRunCommand(ctx, input)(cmd, nil)
	require.NoError(t, ctx.Err(), "watch did not notice a changed workflow under -C")
	require.Error(t, err, "invalid YAML on the third scan must stop the watcher")
	body, err := os.ReadFile(report)
	require.NoError(t, err)
	fields := strings.Fields(string(body))
	require.Len(t, fields, 4)
	require.Equal(t, "first", fields[0])
	require.Equal(t, "second", fields[2])
	require.NotEqual(t, fields[1], fields[3], "watch reused a run ID")
}

func TestWatchSnapshot(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{".git", "build", "output"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
	}
	write := func(file, value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(value), 0o600))
	}
	write(".gitignore", "build/\n*.tmp\n")
	write("src.go", "a")
	options := &Input{workdir: dir, actionCachePath: filepath.Join(dir, "output"), stepSummaryFile: filepath.Join(dir, "summary.md")}
	before, err := snapshot(t.Context(), options)
	require.NoError(t, err)
	for _, ignored := range []string{".git/HEAD", "build/a", "scratch.tmp", "summary.md", "output/log"} {
		write(ignored, "updated")
	}
	after, err := snapshot(t.Context(), options)
	require.NoError(t, err)
	require.Equal(t, before, after)
	write("src.go", "updated")
	after, err = snapshot(t.Context(), options)
	require.NoError(t, err)
	require.NotEqual(t, before, after)
	require.NoError(t, os.Rename(filepath.Join(dir, "src.go"), filepath.Join(dir, "new.go")))
	after, err = snapshot(t.Context(), options)
	require.NoError(t, err)
	require.NotContains(t, after, "src.go")
	require.Contains(t, after, "new.go")
	write(".gitignore", "")
	after, err = snapshot(t.Context(), options)
	require.NoError(t, err)
	require.Contains(t, after, "build/a")
	require.Contains(t, after, "scratch.tmp")
}

func TestWatchCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	err := watchAndRun(ctx, &Input{workdir: t.TempDir()}, func(context.Context) error {
		n++
		cancel()
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 1, n)
}
