package runner

import (
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func TestRunnerPrivateMatrix(t *testing.T) {
	const template = "${{ matrix.shell }}"
	r := &runnerImpl{config: &Config{Workdir: t.TempDir()}}
	job := &model.Job{Steps: []*model.Step{{Shell: template}}, Outputs: map[string]string{"shell": template}}
	run := &model.Run{Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": job}}, JobID: "test"}
	for _, name := range []string{"bash", "sh"} {
		rc := r.newRunContext(t.Context(), run, map[string]interface{}{"shell": name})
		step := &stepRun{Step: rc.steps()[0], RunContext: rc}
		step.setupShell(t.Context())
		require.NoError(t, rc.interpolateOutputs()(t.Context()))
		require.Equal(t, name, step.Step.Shell)
		require.Equal(t, name, rc.Run.Job().Outputs["shell"])
		require.Equal(t, template, job.Steps[0].Shell)
		require.Equal(t, template, job.Outputs["shell"])
	}
}
func TestPublishCells(t *testing.T) {
	job := &model.Job{Outputs: map[string]string{"x": "template"}}
	run := &model.Run{Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": job}}, JobID: "test"}
	var cells []*RunContext
	for _, result := range []string{"failure", "success", "skipped", "success"} {
		c := &RunContext{Run: cellRun(run)}
		c.Run.Job().Result = result
		cells = append(cells, c)
	}
	cells[1].Run.Job().Outputs["x"] = "value"
	cells[3].Run.Job().Outputs["x"] = ""
	publishCells(job, cells)
	require.Equal(t, "failure", job.Result)
	require.Equal(t, "value", job.Outputs["x"])
}
