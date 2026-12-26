package runner

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestCancellationUsesStepSnapshot(t *testing.T) {
	for _, condition := range []string{"always()", "!cancelled()"} {
		t.Run(condition, func(t *testing.T) {
			workdir := t.TempDir()
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				rc := &RunContext{Run: &model.Run{JobID: "test", Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": {}}}}, Config: &Config{Workdir: workdir}, StepResults: map[string]*model.StepResult{}}
				step := &stepRun{Step: &model.Step{ID: "id", Run: "echo ok"}, RunContext: rc, env: map[string]string{}}
				stepCtx, stop := context.WithCancel(ctx)
				defer stop()
				jobCtx, cancel := context.WithCancel(ctx)
				defer cancel()
				stopMonitor := monitorJobCancellation(ctx, jobCtx, rc, condition, step, stepStageMain, stop)
				defer stopMonitor()
				cancel()
				synctest.Wait()
				require.False(t, rc.Cancelled, "a background callback must not write mutable step state")
				require.Equal(t, condition == "always()", stepCtx.Err() == nil)
			})
		})
	}
}
