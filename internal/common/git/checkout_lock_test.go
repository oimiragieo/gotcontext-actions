package git

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCloneLocksByDestination(t *testing.T) {
	started := make(chan struct{})
	var once sync.Once
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		select {
		case <-release:
		case <-r.Context().Done():
		}
		http.NotFound(w, r)
	}))
	defer server.Close()

	dir := filepath.Join(t.TempDir(), "checkout")
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() {
		defer close(first)
		first <- NewGitCloneExecutor(NewGitCloneExecutorInput{URL: server.URL, Ref: "main", Dir: dir})(ctx)
	}()
	defer func() {
		cancel()
		close(release)
		<-first // Join the clone even if an assertion failed while it held its lock.
	}()
	select {
	case <-started:
	case err := <-first:
		t.Fatalf("clone exited before contacting the server: %v", err)
	}

	offline := func(ctx context.Context, dir string) error {
		return NewGitCloneExecutor(NewGitCloneExecutorInput{URL: server.URL, Ref: "main", Dir: dir, OfflineMode: true})(ctx)
	}
	require.ErrorContains(t, offline(t.Context(), t.TempDir()), "unavailable offline")
	wait, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	require.ErrorIs(t, offline(wait, dir+"/."), context.DeadlineExceeded)
	cancel()
	require.Error(t, <-first)
}

func TestCheckoutLocksReleaseCancelledWaiters(t *testing.T) {
	dir := t.TempDir()
	unlock, err := LockCheckout(t.Context(), dir)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = LockCheckout(ctx, dir)
	require.ErrorIs(t, err, context.Canceled)
	unlock()
	checkoutLocks.Lock()
	defer checkoutLocks.Unlock()
	require.Empty(t, checkoutLocks.entries)
}
