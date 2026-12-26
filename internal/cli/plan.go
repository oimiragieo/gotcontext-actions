package cli

import "github.com/oimiragieo/gotcontext-actions/internal/model"

// Inspection shows all jobs by default. Execution needs one triggering event.
func (input *Input) selectPlan(planner model.WorkflowPlanner, args []string, payload *model.EventPayload) (*model.Plan, string, error) {
	inspect := input.list || input.graph
	var event string
	if len(args) > 0 {
		event = args[0]
	} else {
		events := planner.GetEvents()
		if len(events) > 0 && (input.autodetectEvent || !inspect && len(events) == 1) {
			event = events[0]
		}
	}
	if !inspect && event == "" {
		event = "push"
	}

	var plan *model.Plan
	var err error
	switch {
	case input.jobID != "":
		plan, err = planner.PlanJob(input.jobID)
	case event != "":
		plan, err = planner.PlanEventWithPayload(event, payload)
	default:
		plan, err = planner.PlanAll()
	}
	return plan, event, err
}
