package runner

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

// Exercise actual host commands through a local reusable workflow. No
// remote actions, images or network services are required.
func TestLocalReusableMatrixHost(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("host integration needs Node.js")
	}
	root := t.TempDir()
	path := filepath.Join(root, ".github", "workflows", "child.yml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	child := `on:
  workflow_call:
    inputs:
      enabled: {type: boolean, required: true}
concurrency: child
jobs:
  build:
    if: inputs.enabled
    strategy:
      matrix: ${{ fromJSON('{"label":["red","blue"]}') }}
    runs-on: self-hosted
    steps:
      - id: record
        shell: node {0}
        run: |
          require('fs').appendFileSync(process.env.GITHUB_STEP_SUMMARY, 'cell-${{ matrix.label }}\n')
`
	require.NoError(t, os.WriteFile(path, []byte(child), 0o600))
	outer := `on: push
jobs:
  call:
    uses: ./.github/workflows/child.yml
    with:
      enabled: true
`
	planner, err := model.NewSingleWorkflowPlanner("parent.yml", strings.NewReader(outer))
	require.NoError(t, err)
	plan, err := planner.PlanEvent("push")
	require.NoError(t, err)
	summary := filepath.Join(root, "report.md")
	for _, filtered := range []bool{false, true} {
		cfg := &Config{Workdir: root, ActionCacheDir: t.TempDir(), AutoRemove: true, StepSummaryFile: summary, EventName: "push", ConcurrentJobs: 1, StrictPlatforms: true, Platforms: map[string]string{"self-hosted": "-self-hosted"}}
		if filtered {
			cfg.Matrix = map[string]map[string]bool{"label": {"blue": true}}
		}
		r, err := New(cfg)
		require.NoError(t, err)
		require.NoError(t, r.NewPlanExecutor(plan)(t.Context()))
		body, err := os.ReadFile(summary)
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(string(body), "cell-blue"))
		if filtered {
			require.NotContains(t, string(body), "cell-red")
		} else {
			require.Equal(t, 1, strings.Count(string(body), "cell-red"))
		}
	}
}
