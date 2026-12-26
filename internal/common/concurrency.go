package common

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	log "github.com/sirupsen/logrus"
)

type concurrencyKey struct{}

type holderKey struct{ controller *ConcurrencyController }

type concurrencyHolder struct {
	parent *concurrencyHolder
	group  *concurrencyGroup
	done   <-chan struct{}
	cancel context.CancelFunc
	ready  chan struct{}
}

type concurrencyGroup struct {
	active  *concurrencyHolder
	pending []*concurrencyHolder
}

// ConcurrencyController coordinates cancel-in-progress and queue groups for one act run.
type ConcurrencyController struct {
	mu sync.Mutex

	groups map[string]*concurrencyGroup
}

// NewConcurrencyController creates an empty controller.
func NewConcurrencyController() *ConcurrencyController {
	c := &ConcurrencyController{groups: map[string]*concurrencyGroup{}}

	return c
}

func normalizeQueue(queue string) string {
	switch strings.ToLower(strings.TrimSpace(queue)) {
	case "", "single":
		return "single"
	case "max":
		return "max"
	default:
		log.Warnf("unknown concurrency queue %q; using single", queue)
		return "single"
	}
}

// A nested caller holds all ancestor groups until its descendants finish.
// Walk pending requests backwards: if an ancestor is already awaited by
// the target holder, waiting here would close a cycle. c.mu is held.
func closesWaitCycle(parent, target *concurrencyHolder) bool {
	if parent == nil {
		return false
	}
	seen := map[*concurrencyHolder]bool{}
	queue := []*concurrencyHolder{parent}
	for len(queue) > 0 {
		h := queue[0]
		queue = queue[1:]
		for ; h != nil && !seen[h]; h = h.parent {
			seen[h] = true
			if h == target {
				return true
			}
			for _, w := range h.group.pending {
				select {
				case <-w.done: // canceled waiter is draining
				default:
					queue = append(queue, w.parent)
				}
			}
		}
	}
	return false
}

// Acquire serializes the group. Single replaces earlier pending work. Max queues up to 100 callers in FIFO order.
func (c *ConcurrencyController) Acquire(ctx context.Context, group string, cancelInProgress bool, queue string) (context.Context, context.CancelFunc) {
	if c == nil || group == "" || ctx.Err() != nil {
		return ctx, func() {}
	}
	group = strings.ToLower(group)
	parent, _ := ctx.Value(holderKey{c}).(*concurrencyHolder)
	c.mu.Lock()
	g := c.groups[group]
	if g != nil && closesWaitCycle(parent, g.active) {
		c.mu.Unlock()
		denied, cancel := context.WithCancelCause(ctx)
		cancel(errors.Join(context.Canceled, fmt.Errorf("concurrency group %q would create a wait cycle", group)))
		return denied, func() {}
	}
	runCtx, cancel := context.WithCancel(ctx)
	h := &concurrencyHolder{parent: parent, done: runCtx.Done(), cancel: cancel, ready: make(chan struct{})}
	if g == nil {
		g = &concurrencyGroup{active: h}
		c.groups[group] = g
		close(h.ready)
	} else {
		if normalizeQueue(queue) == "single" {
			for _, old := range g.pending {
				old.cancel()
			}
			g.pending = nil
		}
		if len(g.pending) >= 100 {
			cancel()
		} else {
			// Only an admitted replacement may interrupt the active holder.
			if cancelInProgress {
				g.active.cancel()
			}
			g.pending = append(g.pending, h)
		}
	}
	h.group = g
	c.mu.Unlock()

	release := sync.OnceFunc(func() {
		cancel()
		c.mu.Lock()
		defer c.mu.Unlock()
		if g.active != h {
			if i := slices.Index(g.pending, h); i >= 0 {
				g.pending = slices.Delete(g.pending, i, i+1)
			}
			return
		}
		if len(g.pending) == 0 {
			delete(c.groups, group)
			return
		}
		g.active = g.pending[0]
		g.pending = slices.Delete(g.pending, 0, 1)
		close(g.active.ready)
	})
	select {
	case <-h.ready:
	case <-runCtx.Done():
		release()
	}
	return context.WithValue(runCtx, holderKey{c}, h), release
}

// WithConcurrencyController stores the controller on the context.
func WithConcurrencyController(ctx context.Context, cc *ConcurrencyController) context.Context {
	return context.WithValue(ctx, concurrencyKey{}, cc)
}

// GetConcurrencyController retrieves the controller if present.
func GetConcurrencyController(ctx context.Context) *ConcurrencyController {
	if v, ok := ctx.Value(concurrencyKey{}).(*ConcurrencyController); ok {
		return v
	}
	return nil
}
