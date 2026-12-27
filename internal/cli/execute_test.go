package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"
	"github.com/stretchr/testify/require"
)

// Config discovery happens while constructing a command, before flag parsing.
func cliFixture(t *testing.T, useDocker bool) string {
	t.Helper()
	home, project := t.TempDir(), t.TempDir()
	t.Chdir(project)
	oldHome, oldCache := UserHomeDir, CacheHomeDir
	t.Cleanup(func() {
		UserHomeDir, CacheHomeDir = oldHome, oldCache
		xdg.Reload()
	})
	for _, key := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "GH_CONFIG_DIR", "DOCKER_CONFIG"} {
		t.Setenv(key, home)
	}
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		t.Setenv(key, "")
	}
	if !useDocker {
		t.Setenv("DOCKER_HOST", "unix://"+filepath.ToSlash(filepath.Join(home, "disconnected.sock")))
	}
	UserHomeDir, CacheHomeDir = home, home
	xdg.Reload()
	require.Equal(t, home, xdg.ConfigHome)
	return project
}

// Helper function to test main with different os.Args
func testMain(args []string) (exitCode int) {
	// Save original os.Args and defer restoring it
	origArgs := os.Args
	defer func() { os.Args = origArgs }()

	previousExit := exitFunc
	defer func() { exitFunc = previousExit }()

	// Mock os.Exit
	fakeExit := func(code int) {
		exitCode = code
	}
	exitFunc = fakeExit

	// Mock os.Args
	os.Args = args

	// Run the main function
	Execute(context.Background(), "")

	return exitCode
}

func TestMainHelp(t *testing.T) {
	cliFixture(t, false)
	exitCode := testMain([]string{"cmd", "--help"})
	if exitCode != 0 {
		t.Errorf("Expected exit code 0, got %d", exitCode)
	}
}

func TestMainNoArgsError(t *testing.T) {
	cliFixture(t, false)
	// No event or workflow arguments. Suppress token discovery and image prompts.
	exitCode := testMain([]string{"cmd", "-s", "GITHUB_TOKEN=", "-P", "ubuntu-latest=node:22-bookworm-slim", "--dryrun"})
	if exitCode != 1 {
		t.Errorf("Expected exit code 1, got %d", exitCode)
	}
}
