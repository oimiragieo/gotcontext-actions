package gh

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

// The subprocess is a copy of this test binary, never the installed gh CLI.
func TestMain(m *testing.M) {
	if os.Getenv("GCA_GH_FIXTURE") == "1" {
		if len(os.Args) != 3 || os.Args[1] != "auth" || os.Args[2] != "token" {
			os.Exit(2)
		}
		fmt.Println("fixture-first-line")
		fmt.Println("second-line")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestGetToken(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	t.Setenv("GCA_GH_FIXTURE", "1")
	got, err := GetToken(t.Context(), dir)
	require.Error(t, err)
	require.Empty(t, got)
	exe, err := os.Executable()
	require.NoError(t, err)
	src, err := os.Open(exe)
	require.NoError(t, err)
	defer src.Close()
	name := "gh"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dst, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY, 0700)
	require.NoError(t, err)
	_, err = io.Copy(dst, src)
	require.NoError(t, dst.Close())
	require.NoError(t, err)
	got, err = GetToken(t.Context(), dir)
	require.NoError(t, err)
	require.Equal(t, "fixture-first-line", got)
}
