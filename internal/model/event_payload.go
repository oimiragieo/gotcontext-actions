package model

import (
	"fmt"
	"slices"
	"strings"

	"github.com/oimiragieo/gotcontext-actions/internal/workflowpattern"
	log "github.com/sirupsen/logrus"
)

// EventPayload is the subset of webhook data used to select local workflows.
// A missing field leaves its filter undecided rather than eliminating a job.
type EventPayload struct {
	Action      string
	Ref         string
	PullRequest struct{ Base struct{ Ref string } } `json:"pull_request"`
	WorkflowRun struct {
		HeadBranch string `json:"head_branch"`
	} `json:"workflow_run"`
	MergeGroup struct {
		BaseRef string `json:"base_ref"`
	} `json:"merge_group"`
	Size          *int
	Before, After string
	Commits       []struct {
		ID                       string
		Added, Removed, Modified []string
	}
}

type eventFilters map[string]any

func (f eventFilters) patterns(key string) ([]string, error) {
	switch value := f[key].(type) {
	case nil:
		return nil, nil
	case string:
		return []string{value}, nil
	case []any:
		var patterns []string
		for _, item := range value {
			s, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("%s requires string patterns", key)
			}
			patterns = append(patterns, s)
		}
		return patterns, nil
	default:
		return nil, fmt.Errorf("%s requires string patterns", key)
	}
}

func (f eventFilters) has(key string) bool {
	return f[key] != nil || f[key+"-ignore"] != nil
}

func (f eventFilters) match(key string, values []string) (bool, error) {
	ignore := f[key+"-ignore"] != nil
	if ignore {
		if f[key] != nil {
			return false, fmt.Errorf("cannot combine %s and %s-ignore", key, key)
		}
		key += "-ignore"
	}
	patterns, err := f.patterns(key)
	if err != nil {
		return false, err
	}
	compiled, err := workflowpattern.CompilePatterns(patterns...)
	if err != nil {
		return false, err
	}
	trace := &workflowpattern.EmptyTraceWriter{}
	if ignore {
		return !workflowpattern.Filter(compiled, values, trace), nil
	}
	return !workflowpattern.Skip(compiled, values, trace), nil
}

func (f eventFilters) matchesType(action string) (bool, error) {
	if action == "" || f["types"] == nil {
		return true, nil
	}
	types, err := f.patterns("types")
	return slices.Contains(types, action), err
}

func (e *EventPayload) matches(w *Workflow, event string) (bool, error) {
	raw, _ := w.OnEvent(event).(map[string]any)
	f := eventFilters(raw)
	if len(f) == 0 {
		return true, nil
	}
	if ok, err := f.matchesType(e.Action); err != nil || !ok {
		return ok, err
	}
	var branch string
	switch event {
	case "push":
		if tag, ok := strings.CutPrefix(e.Ref, "refs/tags/"); ok {
			if !f.has("tags") {
				return !f.has("branches"), nil
			}
			// GitHub does not apply path filters to tag pushes.
			return f.match("tags", []string{tag})
		}
		if name, ok := strings.CutPrefix(e.Ref, "refs/heads/"); ok {
			branch = name
		}
		if branch != "" && f.has("tags") && !f.has("branches") {
			return false, nil
		}
	case "pull_request", "pull_request_target":
		branch = e.PullRequest.Base.Ref
	case "workflow_run":
		branch = e.WorkflowRun.HeadBranch
	case "merge_group":
		branch = strings.TrimPrefix(e.MergeGroup.BaseRef, "refs/heads/")
	}
	if branch != "" && f.has("branches") {
		ok, err := f.match("branches", []string{branch})
		if err != nil || !ok {
			return ok, err
		}
	}
	if !f.has("paths") {
		return true, nil
	}
	if files, known := e.changedPaths(); known {
		return f.match("paths", files)
	}
	log.Debugf("Cannot evaluate paths for %s without a complete set of changed files", w.File)
	return true, nil
}

func (e *EventPayload) changedPaths() ([]string, bool) {
	if len(e.Commits) == 0 || len(e.Commits) > 1000 || (e.Size != nil && *e.Size != len(e.Commits)) {
		return nil, false
	}
	// Push webhooks need not contain size. In its absence require both
	// endpoints and the advertised head before excluding a local workflow.
	if e.Size == nil && (e.Before == "" || e.After == "") {
		return nil, false
	}
	if e.After != "" && e.Commits[len(e.Commits)-1].ID != e.After {
		return nil, false
	}
	var files []string
	for _, commit := range e.Commits {
		if commit.Added == nil || commit.Removed == nil || commit.Modified == nil {
			return nil, false
		}
		files = append(files, commit.Added...)
		files = append(files, commit.Removed...)
		files = append(files, commit.Modified...)
	}
	return files, true
}
