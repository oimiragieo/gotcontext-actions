package runner

import (
	"context"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestFailedCellStopsMatrixOnly(t *testing.T) {
	for _, failFast := range []bool{false, true} {
		job := &model.Job{}
		run := &model.Run{JobID: "build", Workflow: &model.Workflow{Jobs: map[string]*model.Job{"build": job}}}
		first := &RunContext{Run: cellRun(run)}
		second := &RunContext{Run: cellRun(run)}
		ran := false
		// Step failures are recorded on the job while the executor returns nil.
		exec := matrixExecutor(1, failFast, []*RunContext{first, second}, []common.Executor{
			func(context.Context) error { first.result("failure"); return nil },
			func(context.Context) error { ran = true; second.result("success"); return nil },
		})
		downstream := false
		err := exec.Then(func(context.Context) error { downstream = true; return nil })(t.Context())
		require.NoError(t, err)
		require.True(t, downstream)
		require.Equal(t, !failFast, ran)
	}
}
