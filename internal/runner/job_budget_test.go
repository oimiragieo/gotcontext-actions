package runner

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
)

func TestNestedJobBudget(t *testing.T) {
	for _, capacity := range []int{1, 2} {
		synctest.Test(t, func(t *testing.T) {
			var gate = make(chan struct{})
			var started = make(chan struct{}, 4)
			leaf := withJobPermit(func(context.Context) error { started <- struct{}{}; <-gate; return nil })
			// Each branch represents a reusable workflow with its own matrix.
			nested := wrapPlanWithConcurrency(capacity, common.NewParallelExecutor(2, leaf, leaf))
			outer := wrapPlanWithConcurrency(capacity, common.NewParallelExecutor(2, nested, nested))
			done := make(chan error, 1)
			go func() { done <- outer(t.Context()) }()
			synctest.Wait()
			got := len(started)
			close(gate)
			require.NoError(t, <-done)
			require.Equal(t, capacity, got)
			require.Len(t, started, 4)
		})
	}
}
