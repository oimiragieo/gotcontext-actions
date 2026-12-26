package runner

import (
	"bytes"
	"context"
	"errors"
	"io"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestRunnerFileCommands(t *testing.T) {
	for _, prepare := range []bool{true, false} {
		cm := &containerMock{}
		rc := &RunContext{Run: &model.Run{JobID: "test", Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": {}}}}, Config: &Config{Workdir: t.TempDir()}, JobContainer: cm, StepResults: map[string]*model.StepResult{}}
		step := &stepRun{Step: &model.Step{ID: "id", Run: "echo ok", Shell: "bash"}, RunContext: rc, env: map[string]string{}}
		rc.ExprEval = rc.NewExpressionEvaluator(t.Context())
		fail := errors.New("command failed")
		cm.On("Copy", mock.Anything, mock.Anything).Return(func(context.Context) error {
			if prepare {
				return fail
			}
			return nil
		})
		cm.On("UpdateFromEnv", mock.Anything, mock.Anything).Return(func(context.Context) error {
			if !prepare {
				return fail
			}
			return nil
		})
		cm.On("GetContainerArchive", mock.Anything, mock.Anything).Return(io.NopCloser(&bytes.Buffer{}), nil)
		ran := false
		err := runStepExecutor(step, stepStageMain, func(context.Context) error { ran = true; return nil })(t.Context())
		require.ErrorIs(t, err, fail)
		require.Equal(t, !prepare, ran)
		require.Equal(t, model.StepStatusFailure, rc.StepResults["id"].Conclusion)
		require.Equal(t, "failure", rc.getJobContext().Status)
	}
}
