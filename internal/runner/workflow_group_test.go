package runner

import (
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestWorkflowGroupIsNotReacquiredPerJob(t *testing.T) {
	ctx := common.WithConcurrencyController(t.Context(), common.NewConcurrencyController())
	job := &model.Job{}
	w := &model.Workflow{Concurrency: &model.Concurrency{Group: "deploy"}, Jobs: map[string]*model.Job{"first": job}}
	run := &model.Run{JobID: "first", Workflow: w}
	rc := (&runnerImpl{config: &Config{Workdir: t.TempDir()}}).newRunContext(ctx, run, nil)
	got, release := acquireJobConcurrency(ctx, rc)
	defer release()
	require.Equal(t, ctx, got)
	job.Concurrency = &model.Concurrency{Group: "jobs"}
	got, release = acquireJobConcurrency(ctx, rc)
	defer release()
	require.NotEqual(t, ctx, got)

}
