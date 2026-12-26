package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestPlanTypedInputs(t *testing.T) {
	for _, event := range []string{"workflow_dispatch", "workflow_call", "reusable"} {
		for _, tc := range []struct{ name, value, def, want string }{
			{"typed_true", "true", "", "true"},
			{"typed_false", "false", "", "false"},
			{"default_true", "", "true", "true"},
			{"default_false", "", "false", "false"},
			{"missing", "", "", ""},
			{"invalid", `"other"`, "", ""},
		} {
			t.Run(event+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				trigger := event
				if trigger == "reusable" {
					trigger = "workflow_call"
				}
				def := ""
				if tc.def != "" {
					def = ", default: " + tc.def
				}
				// The unsupported platform is a tripwire. Only the wrong type or
				// value reaches platform selection, and no container can be launched.
				workflow := fmt.Sprintf(`on:
  %s:
    inputs:
      flag: {type: boolean, required: true%s}
jobs:
  check:
    if: toJSON(inputs.flag) != '%s'
    runs-on: unavailable
    steps:
      - run: echo unexpected
`, trigger, def, tc.want)
				cfg := &Config{Workdir: root, EventName: event, StrictPlatforms: true, ConcurrentJobs: 1}
				if event == "reusable" {
					path := filepath.Join(root, ".github", "workflows", "child.yml")
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
					require.NoError(t, os.WriteFile(path, []byte(workflow), 0o600))
					cfg.EventName = "push"
					workflow = "on: push\njobs:\n  call:\n    uses: ./.github/workflows/child.yml\n"
					if tc.value != "" {
						workflow += "    with:\n      flag: " + tc.value + "\n"
					}
				} else if tc.value != "" {
					cfg.EventPath = filepath.Join(root, "event.json")
					require.NoError(t, os.WriteFile(cfg.EventPath, []byte(`{"inputs":{"flag":`+tc.value+`}}`), 0o600))
				}
				planner, err := model.NewSingleWorkflowPlanner("inputs.yml", strings.NewReader(workflow))
				require.NoError(t, err)
				plan, err := planner.PlanEvent(cfg.EventName)
				require.NoError(t, err)
				require.NotEmpty(t, plan.Stages)
				r, err := New(cfg)
				require.NoError(t, err)
				err = r.NewPlanExecutor(plan)(t.Context())
				if tc.want == "" {
					require.ErrorContains(t, err, "input \"flag\"")
					return
				}
				require.NoError(t, err)
			})
		}
	}
}
