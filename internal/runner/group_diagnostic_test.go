package runner

import (
	"context"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestNestedGroupReportsAncestor(t *testing.T) {
	ctx := common.WithConcurrencyController(t.Context(), common.NewConcurrencyController())
	job := &model.Job{Uses: "./.github/workflows/unused.yml", Concurrency: &model.Concurrency{Group: "DEPLOY"}}
	wf := &model.Workflow{Jobs: map[string]*model.Job{"nested": job}}
	run := &model.Run{Workflow: wf, JobID: "nested"}
	rc := (&runnerImpl{config: &Config{Workdir: t.TempDir()}}).newRunContext(ctx, run, nil)
	parent, release := acquireGroup(ctx, rc, &model.Concurrency{Group: "deploy"})
	defer release()
	exec, err := rc.Executor()
	require.NoError(t, err)
	err = exec(parent)
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "already held by caller")
	require.NoError(t, parent.Err())
}
