package common

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestConcurrencyNestedWaitCycle(t *testing.T) {
	for _, indirect := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			cc := NewConcurrencyController()
			a, endA := cc.Acquire(t.Context(), "a", false, "")
			defer endA()
			b, endB := cc.Acquire(t.Context(), "b", false, "")
			defer endB()
			c, endC := cc.Acquire(t.Context(), "c", false, "")
			defer endC()
			wait := func(parent context.Context, target string) <-chan error {
				out := make(chan error, 1)
				go func() {
					child, done := cc.Acquire(parent, target, false, "")
					out <- context.Cause(child)
					done()
				}()
				synctest.Wait()
				return out
			}
			ab := wait(a, "b")
			var bc <-chan error
			closing := b
			if indirect {
				bc = wait(b, "c")
				closing = c
			}
			require.Empty(t, ab)
			require.Empty(t, bc)
			// Closing the cycle must not replace pending work or cancel c.
			rejected := wait(closing, "A")
			require.Len(t, rejected, 1, "cyclic acquisition must return without waiting")
			err := <-rejected
			require.ErrorIs(t, err, context.Canceled)
			require.ErrorContains(t, err, "cycle")
			require.NoError(t, closing.Err())
			endC()
			if indirect {
				require.NoError(t, <-bc)
			}
			endB()
			require.NoError(t, <-ab)
			endA()
			synctest.Wait()
			require.Empty(t, cc.groups)
		})
	}
}
