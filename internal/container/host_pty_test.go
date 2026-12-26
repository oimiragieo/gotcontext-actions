//go:build linux || darwin

package container

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHostPTYFlush(t *testing.T) {
	master, slave, err := openPty()
	require.NoError(t, err)
	master.Close()
	slave.Close()
	for _, tc := range []struct {
		command, want string
		fails         bool
	}{
		{"printf line", "line\n", false},
		{"printf 'line\\n'; exit 13", "line\n", true},
		{"printf 'one\\004two'", "one\x04two\n", false},
	} {
		t.Run(tc.command, func(t *testing.T) {
			var out bytes.Buffer
			env := HostEnvironment{Path: t.TempDir(), StdOut: &out}
			err := env.Exec([]string{"/bin/sh", "-c", tc.command}, nil, "", "")(t.Context())
			if tc.fails {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, tc.want, out.String())
		})
	}
}

type failingOutput struct{ err error }

func (f failingOutput) Write([]byte) (int, error) { return 0, f.err }

func TestHostPTYWriteError(t *testing.T) {
	env := HostEnvironment{Path: t.TempDir(), StdOut: failingOutput{io.ErrClosedPipe}}
	done := make(chan error, 1)
	go func() { done <- env.Exec([]string{"/bin/sh", "-c", "printf line"}, nil, "", "")(t.Context()) }()
	select {
	case err := <-done:
		require.ErrorIs(t, err, io.ErrClosedPipe)
	case <-time.After(5 * time.Second):
		t.Fatal("output worker never stopped")
	}
}

func TestHostPTYCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	env := HostEnvironment{Path: t.TempDir(), StdOut: io.Discard}
	done := make(chan error, 1)
	go func() { done <- env.Exec([]string{"/bin/sleep", "60"}, nil, "", "")(ctx) }()
	select {
	case err := <-done:
		require.ErrorContains(t, err, "cancelled")
	case <-time.After(5 * time.Second):
		t.Fatal("cancelled command did not drain")
	}
}

func TestHostPTYOutputEIO(t *testing.T) {
	env := HostEnvironment{Path: t.TempDir(), StdOut: failingOutput{syscall.EIO}}
	err := env.Exec([]string{"/bin/sh", "-c", "printf line"}, nil, "", "")(t.Context())
	require.ErrorIs(t, err, syscall.EIO)
}

func TestHostPTYBoundedDrain(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", "printf done")
	master, slave, err := setupPty(cmd, "")
	require.NoError(t, err)
	// Simulate a descendant retaining a slave descriptor after cmd.Wait.
	held, err := os.OpenFile(slave.Name(), os.O_RDWR|syscall.O_NOCTTY, 0)
	require.NoError(t, err)
	defer held.Close()
	var out bytes.Buffer
	done := make(chan error, 1)
	go func() { done <- runPTY(cmd, master, slave, &out) }()
	select {
	case err := <-done:
		require.NoError(t, err)
		require.Equal(t, "done\n", out.String())
	case <-time.After(4 * time.Second):
		t.Fatal("an inherited descriptor prevented drain")
	}
}
