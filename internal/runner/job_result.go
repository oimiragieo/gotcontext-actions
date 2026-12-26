package runner

import (
	"maps"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

// Each cell mutates its own steps, outputs and result. Dependencies already
// published by earlier stages remain available for expression evaluation.
func cellRun(src *model.Run) *model.Run {
	run := *src
	wf := *src.Workflow
	wf.Jobs = maps.Clone(wf.Jobs)
	job := *src.Job()
	job.Result = ""
	job.Outputs = maps.Clone(job.Outputs)
	job.Steps = make([]*model.Step, len(job.Steps))
	for i, s := range src.Job().Steps {
		if s != nil {
			step := *s
			step.With = maps.Clone(s.With)
			job.Steps[i] = &step
		}
	}
	wf.Jobs[run.JobID] = &job
	run.Workflow = &wf
	return &run
}

func storeJobResult(job *model.Job, result string) {
	if job != nil {
		job.Result = result
	}
}

func publishCells(job *model.Job, cells []*RunContext) {
	job.Result = "skipped"
	job.Outputs = map[string]string{}
	for _, cell := range cells {
		j := cell.Run.Job()
		switch j.Result {
		case "failure":
			job.Result = "failure"
		case "success":
			if job.Result != "failure" {
				job.Result = "success"
			}
			for k, v := range j.Outputs {
				if v != "" || job.Outputs[k] == "" {
					job.Outputs[k] = v
				}
			}
		}
	}
}
