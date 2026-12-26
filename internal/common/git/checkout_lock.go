package git

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

type checkoutLock struct {
	token chan struct{}
	users int
}

var checkoutLocks = struct {
	sync.Mutex
	entries map[string]*checkoutLock
}{entries: make(map[string]*checkoutLock)}

// LockCheckout serializes changes to one cache destination. Holders and
// waiters both keep the entry alive until cancellation or release.
func LockCheckout(ctx context.Context, dir string) (func(), error) {
	key, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	checkoutLocks.Lock()
	entry := checkoutLocks.entries[key]
	if entry == nil {
		entry = &checkoutLock{token: make(chan struct{}, 1)}
		checkoutLocks.entries[key] = entry
	}
	entry.users++
	checkoutLocks.Unlock()
	drop := func() {
		checkoutLocks.Lock()
		defer checkoutLocks.Unlock()
		entry.users--
		if entry.users == 0 {
			delete(checkoutLocks.entries, key)
		}
	}
	release := func() { <-entry.token; drop() }
	select {
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	case entry.token <- struct{}{}:
		if err := ctx.Err(); err != nil {
			release()
			return nil, err
		}
		return release, nil
	}
}
