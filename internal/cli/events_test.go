package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEventPayloadSelection(t *testing.T) {
	const workflow = "on:\n  push:\n    branches: [main, 'feature/**', '!feature/private/**']\n    paths: ['src/**', '!src/docs/**']\n  pull_request:\n    types: [opened]\n    branches: [main]\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}"
	for _, tt := range []struct {
		name, event, payload string
		want                 bool
	}{
		{"branch", "push", `{"ref":"refs/heads/dev"}`, false},
		{"negated", "push", `{"ref":"refs/heads/feature/private/ui"}`, false},
		{"tag", "push", `{"ref":"refs/tags/main"}`, false},
		{"no paths", "push", `{"ref":"refs/heads/main"}`, true},
		{"incomplete", "push", `{"size":2,"commits":[{"added":["README.md"]}]}`, true},
		{"no count or head", "push", `{"commits":[{"added":["README.md"],"removed":[],"modified":[]}]}`, true},
		{"missing files", "push", `{"size":1,"commits":[{"added":["README.md"]}]}`, true},
		{"missing head", "push", `{"after":"second","commits":[{"id":"first","added":[],"removed":[],"modified":["README.md"]}]}`, true},
		{"complete webhook", "push", `{"before":"first","after":"second","commits":[{"id":"second","added":[],"removed":[],"modified":["README.md"]}]}`, false},
		{"excluded", "push", `{"ref":"refs/heads/main","size":1,"commits":[{"added":["src/docs/a.md"],"modified":[],"removed":[]}]}`, false},
		{"removed", "push", `{"ref":"refs/heads/main","commits":[{"removed":["src/main.go"]}]}`, true},
		{"pr type", "pull_request", `{"action":"closed","pull_request":{"base":{"ref":"main"}}}`, false},
		{"pr base", "pull_request", `{"action":"opened","pull_request":{"base":{"ref":"dev"},"head":{"ref":"main"}}}`, false},
		{"pr head", "pull_request", `{"action":"opened","pull_request":{"base":{"ref":"main"},"head":{"ref":"dev"}}}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := filepath.Join(t.TempDir(), "event.json")
			require.NoError(t, os.WriteFile(event, []byte(tt.payload), 0o600))
			// A matching job must reach provider selection, without contacting a cloud.
			err := runWorkflowCommand(t, workflow, "--cloud=invalid", "-e", event, tt.event)
			if tt.want {
				require.ErrorContains(t, err, "unknown cloud")
			} else {
				require.ErrorContains(t, err, "Could not find any stages")
			}
			if !tt.want {
				err = runWorkflowCommand(t, workflow, "--cloud=invalid", "-e", event, "-j", "build", tt.event)
				require.ErrorContains(t, err, "unknown cloud")
			}
		})
	}
}

func TestEventPayloadIgnore(t *testing.T) {
	const workflow = "on:\n  push:\n    branches-ignore: ['old/**']\n    tags: ['v*']\n    paths-ignore: ['docs/**']\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}"
	for _, tt := range []struct {
		name, payload string
		want          bool
	}{
		{"tag ignores paths", `{"ref":"refs/tags/v1","commits":[{"modified":["docs/index"]}]}`, true},
		{"tag rejected", `{"ref":"refs/tags/test"}`, false},
		{"branch ignored", `{"ref":"refs/heads/old/stale"}`, false},
		{"all files ignored", `{"ref":"refs/heads/main","size":1,"commits":[{"added":["docs/a","docs/b"],"removed":[],"modified":[]}]}`, false},
		{"one file included", `{"ref":"refs/heads/main","size":1,"commits":[{"added":["docs/a","main.go"],"removed":[],"modified":[]}]}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := filepath.Join(t.TempDir(), "event.json")
			require.NoError(t, os.WriteFile(event, []byte(tt.payload), 0o600))
			err := runWorkflowCommand(t, workflow, "--cloud=invalid", "-e", event, "push")
			if tt.want {
				require.ErrorContains(t, err, "unknown cloud")
			} else {
				require.ErrorContains(t, err, "Could not find any stages")
			}
		})
	}
}

func TestEventPayloadErrors(t *testing.T) {
	const workflow = "on: {push: {branches: [main], branches-ignore: [test]}}\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}"
	for _, tt := range []struct{ payload, message string }{
		{"null", "event payload must be a JSON object"},
		{"{", "read event payload"},
		{`{"ref":"refs/heads/main"}`, "cannot combine branches and branches-ignore"},
	} {
		event := filepath.Join(t.TempDir(), "event.json")
		require.NoError(t, os.WriteFile(event, []byte(tt.payload), 0o600))
		require.ErrorContains(t, runWorkflowCommand(t, workflow, "--list", "-e", event, "push"), tt.message)
	}
}
