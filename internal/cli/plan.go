package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

// planRun returns no executable work for validation or inspection. Keep a
// partial plan and its diagnostic together when the planner returns both.
func (input *Input) planRun(args []string) (*workflowRun, error) {
	planner, err := model.NewWorkflowPlanner(input.WorkflowsPath(), input.noWorkflowRecurse, input.strict)
	if err != nil {
		return nil, err
	}

	if input.validate {
		plan, err := planner.PlanAll()
		if err != nil {
			return nil, err
		}
		if len(plan.Stages) == 0 {
			return nil, errors.New("no jobs found to validate")
		}
		return nil, nil
	}

	var eventData []byte
	var payload *model.EventPayload
	if input.eventPath != "" {
		eventData, err = os.ReadFile(input.EventPath())
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(eventData, &payload); err != nil {
			return nil, fmt.Errorf("read event payload: %w", err)
		}
		if payload == nil {
			return nil, errors.New("event payload must be a JSON object")
		}
	}

	plan, eventName, plannerErr := input.selectPlan(planner, args, payload)
	if plan == nil {
		return nil, plannerErr
	}
	if input.list {
		return nil, errors.Join(printList(plan), plannerErr)
	}
	if input.graph {
		return nil, errors.Join(drawGraph(plan), plannerErr)
	}
	if len(plan.Stages) == 0 {
		if plannerErr != nil {
			return nil, plannerErr
		}
		return nil, errors.New("Could not find any stages to run. View the valid jobs with `gotcontext-actions --list`")
	}
	return &workflowRun{plan: plan, eventName: eventName, eventData: eventData}, plannerErr
}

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
