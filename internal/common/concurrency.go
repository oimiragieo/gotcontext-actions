package common

import (
	"context"
	"slices"
	"strings"
	"sync"

	log "github.com/sirupsen/logrus"
)

type concurrencyKey struct{}

type concurrencyHolder struct {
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

// Acquire serializes the group. Single replaces earlier pending work. Max queues up to 100 callers in FIFO order.
func (c *ConcurrencyController) Acquire(ctx context.Context, group string, cancelInProgress bool, queue string) (context.Context, context.CancelFunc) {
	if c == nil || group == "" || ctx.Err() != nil {
		return ctx, func() {}
	}
	group = strings.ToLower(group)
	runCtx, cancel := context.WithCancel(ctx)
	h := &concurrencyHolder{cancel: cancel, ready: make(chan struct{})}
	c.mu.Lock()
	g := c.groups[group]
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
	return runCtx, release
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
