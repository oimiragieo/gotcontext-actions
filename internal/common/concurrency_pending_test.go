package common

import (
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
)

func TestConcurrencyPending(t *testing.T) {
	for _, queue := range []string{"single", "max"} {
		t.Run(queue, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cc := NewConcurrencyController()
				held, release := cc.Acquire(t.Context(), "DEPLOY", false, queue)
				defer release()
				n := 2
				if queue == "max" {
					n = 101
				}
				results := make(chan int, n)
				for i := 1; i <= n; i++ {
					go func() {
						ctx, done := cc.Acquire(t.Context(), "deploy", i == 101, queue)
						defer done()
						if ctx.Err() != nil {
							results <- -i
							return
						}
						results <- i
					}()
					synctest.Wait()
					if i == 1 {
						require.Empty(t, results, "no competing holder while group is busy")
					}
				}
				synctest.Wait()
				require.Len(t, results, 1)
				if queue == "single" {
					require.Equal(t, -1, <-results)
				} else {
					require.Equal(t, -101, <-results)
					require.NoError(t, held.Err(), "overflow must not cancel the active holder")
				}
				release()
				synctest.Wait()
				require.Len(t, results, n-1)
				for i := 1; i < n; i++ {
					expected := i
					if queue == "single" {
						expected = 2
					}
					require.Equal(t, expected, <-results)
				}
			})
		})
	}
}
