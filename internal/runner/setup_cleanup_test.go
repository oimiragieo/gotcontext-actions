package runner

import (
	"context"
	"errors"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestRunnerSetupCleanup(t *testing.T) {
	ctx := common.WithJobErrorContainer(t.Context())
	call := &model.Step{ID: "check"}
	job := &model.Job{Steps: []*model.Step{call}}
	rc := &RunContext{Run: &model.Run{JobID: "test", Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": job}}}, Config: &Config{AutoRemove: true, Workdir: t.TempDir()}}
	info, sf, step := &jobInfoMock{}, &stepFactoryMock{}, &stepMock{}
	info.On("steps").Return(job.Steps)
	info.On("matrix").Return(map[string]interface{}{})
	info.On("result", "failure")
	setup := errors.New("late service failure")
	info.On("startContainer").Return(func(context.Context) error { return setup })
	var cleaned []string
	for _, name := range []string{"stopContainer", "closeContainer"} {
		info.On(name).Return(func(ctx context.Context) error {
			require.NoError(t, ctx.Err())
			cleaned = append(cleaned, name)
			return nil
		})
	}
	info.On("interpolateOutputs").Return(func(context.Context) error { return nil }).Maybe()
	sf.On("newStep", call, rc).Return(step, nil)
	for _, stage := range []string{"pre", "main", "post"} {
		step.On(stage).Return(func(context.Context) error { t.Fatalf("ran %s after failed setup", stage); return nil })
	}
	require.ErrorIs(t, newJobExecutor(info, sf, rc)(ctx), setup)
	require.Equal(t, []string{"stopContainer", "closeContainer"}, cleaned)
}
