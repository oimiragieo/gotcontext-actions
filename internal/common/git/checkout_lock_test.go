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
	defer close(release)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	dir := filepath.Join(t.TempDir(), "checkout")
	start := func(ctx context.Context, dir, url string) <-chan error {
		done := make(chan error, 1)
		go func() { done <- NewGitCloneExecutor(NewGitCloneExecutorInput{URL: url, Ref: "main", Dir: dir})(ctx) }()
		return done
	}
	first := start(ctx, dir, server.URL)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first clone did not start")
	}
	other := start(t.Context(), filepath.Join(t.TempDir(), "other"), "http://127.0.0.1:0/no-repo")
	select {
	case err := <-other:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("different path blocked by first clone")
	}
	wait, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	second := start(wait, dir+"/.", server.URL)
	select {
	case err := <-second:
		require.ErrorIs(t, err, context.DeadlineExceeded)
	case <-time.After(2 * time.Second):
		t.Fatal("blocked waiter did not cancel")
	}
	cancel()
	select {
	case err := <-first:
		require.Error(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("blocked clone did not cancel")
	}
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
