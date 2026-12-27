package runner

import (
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestEmptyMatrixScheduling(t *testing.T) {
	const excluded = "{os: [linux], exclude: [{os: linux}]}"
	for _, tc := range []struct {
		name, matrix string
		filter       bool
		want         []map[string]any
	}{
		{"excluded", excluded, false, []map[string]any{}},
		{"re-added", "{os: [linux], exclude: [{os: linux}], include: [{os: linux}]}", false, []map[string]any{{"os": "linux"}}},
		{"filtered", "{os: [linux]}", true, []map[string]any{{"os": "linux"}}},
		{"no strategy", "", false, []map[string]any{{}}},
		{"empty axes", "{}", false, []map[string]any{{}}},
		{"empty axis", "{os: []}", false, []map[string]any{{}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workflow := "on: push\njobs:\n  test:\n    runs-on: unavailable\n"
			if tc.matrix != "" {
				workflow += "    strategy:\n      matrix: " + tc.matrix + "\n"
			}
			workflow += "    steps:\n      - run: echo unexpected\n"
			planner, err := model.NewSingleWorkflowPlanner("matrix.yml", strings.NewReader(workflow))
			require.NoError(t, err)
			plan, err := planner.PlanEvent("push")
			require.NoError(t, err)
			job := plan.Stages[0].Runs[0].Job()
			cells, err := job.GetMatrixes()
			require.NoError(t, err)
			require.Equal(t, tc.want, cells)
			cfg := &Config{Workdir: t.TempDir(), EventName: "push", ConcurrentJobs: 1, StrictPlatforms: true}
			if tc.filter {
				cfg.Matrix = map[string]map[string]bool{"os": {"windows": true}}
			}
			r, err := New(cfg)
			require.NoError(t, err)
			err = r.NewPlanExecutor(plan)(t.Context())
			if len(tc.want) == 0 || tc.filter {
				require.NoError(t, err)
				require.Equal(t, "skipped", job.Result)
				return
			}
			// A scheduled cell must reach platform selection. No host or Docker job is started.
			require.ErrorContains(t, err, "unsupported platform")
		})
	}
}
