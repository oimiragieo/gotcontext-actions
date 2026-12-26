package runner

import (
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestRunnerMatrixFailure(t *testing.T) {
	for _, matrix := range []string{
		"{os: [linux], exclude: [{missing: linux}]}",
		"${{ fromJSON('not-json') }}",
	} {
		t.Run(matrix, func(t *testing.T) {
			planner, err := model.NewSingleWorkflowPlanner("matrix.yml", strings.NewReader("on: push\njobs:\n  verify:\n    runs-on: ubuntu-latest\n    strategy:\n      matrix: "+matrix+"\n    steps:\n      - run: echo hello\n"))
			require.NoError(t, err)
			plan, err := planner.PlanEvent("push")
			require.NoError(t, err)
			r, err := New(&Config{Workdir: t.TempDir(), EventName: "push"})
			require.NoError(t, err)
			err = r.NewPlanExecutor(plan)(t.Context())
			require.ErrorContains(t, err, "verify")
			require.ErrorContains(t, err, "matrix")
			require.Equal(t, "failure", plan.Stages[0].Runs[0].Job().Result)
		})
	}
}
