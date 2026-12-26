package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func runWorkflowCommand(t *testing.T, workflow string, flags ...string) error {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test.yml"), []byte(workflow), 0o600))
	args := []string{"-C", dir, "-W", "test.yml", "--secret=GITHUB_TOKEN="}
	cmd, _ := cloudCommand(t, append(args, flags...)...)
	return cmd.RunE(cmd, cmd.Flags().Args())
}

func TestValidateWorkflow(t *testing.T) {
	const valid = "on: push\njobs: {build: {runs-on: ubuntu-latest, steps: [{run: echo}]}}"
	for _, tc := range []struct{ name, workflow, want string }{
		{"trigger", "jobs: {build: {runs-on: linux}}", "required property \"on\""},
		{"jobs", "on: push", "required property \"jobs\""},
		{"job", "on: push\njobs: {build: {steps: [{run: echo}]}}", "required property \"runs-on\""},
		{"step", "on: push\njobs: {build: {runs-on: linux, steps: [{name: incomplete}]}}", "required property \"run\""},
		{"unknown need", "on: push\njobs: {build: {runs-on: linux, needs: missing}}", "dependency graph"},
		{"cycle", "on: push\njobs: {a: {runs-on: linux, needs: b}, b: {runs-on: linux, needs: a}}", "dependency graph"},
		{"no jobs", "on: push\njobs: {}", "no jobs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := runWorkflowCommand(t, tc.workflow, "--validate", "--strict")
			require.ErrorContains(t, err, tc.want)
		})
	}
	require.NoError(t, runWorkflowCommand(t, valid, "--strict", "--validate"))
	require.NoError(t, runWorkflowCommand(t, "jobs: {build: {runs-on: linux}}", "--validate"))
	require.NoError(t, runWorkflowCommand(t, "on: push\njobs: {call: {uses: ./.github/workflows/job.yml}}", "--validate", "--strict"))
}

func TestInvalidRunID(t *testing.T) {
	const wf = "on: push\njobs: {a: {runs-on: linux}}"
	for _, value := range []string{"0", "004", "-1", "abc", "+7", "9223372036854775808"} {
		err := runWorkflowCommand(t, wf, "--cloud=invalid", "--env=GITHUB_RUN_ID="+value)
		require.ErrorContains(t, err, "GITHUB_RUN_ID")
	}
}

func TestEmptyCloudPlan(t *testing.T) {
	const wf = "on: push\njobs: {a: {runs-on: linux}}"
	err := runWorkflowCommand(t, wf, "--cloud=invalid", "-j", "missing")
	require.ErrorContains(t, err, "Could not find any stages")
	require.NotContains(t, err.Error(), "invalid")
	err = runWorkflowCommand(t, "on: push\njobs: {a: {runs-on: linux, needs: missing}}", "--cloud=invalid")
	require.ErrorContains(t, err, "dependency graph")
	require.NotContains(t, err.Error(), "invalid")
}

func TestInspectPlanSkipsRunSetup(t *testing.T) {
	const workflow = "on: push\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}"
	for _, view := range []string{"--list", "--graph"} {
		require.NoError(t, runWorkflowCommand(t, workflow, view, "--env=GITHUB_RUN_ID=invalid"))
		require.NoError(t, runWorkflowCommand(t, workflow, view, "--env=GITHUB_RUN_ID=invalid", "-j", "build"))
		require.ErrorContains(t, runWorkflowCommand(t, "on: push\njobs: {build: {runs-on: linux, needs: missing}}", view), "dependency graph")
	}
}

func TestRunInputErrors(t *testing.T) {
	const workflow = "on: push\njobs: {build: {runs-on: linux, steps: [{run: echo}]}}"
	run := func(flag string) error {
		return runWorkflowCommand(t, workflow, "--cloud=invalid", flag)
	}
	t.Run("matrix", func(t *testing.T) {
		for _, flag := range []string{"--matrix=missing", "--matrix=:value"} {
			require.ErrorContains(t, run(flag), "--matrix")
		}
		require.ErrorContains(t, run("--matrix=image=node:24"), "unknown cloud")
	})
	t.Run("files", func(t *testing.T) {
		for _, name := range []string{"bad.yml", "bad.env"} {
			file := filepath.Join(t.TempDir(), name)
			body := "key: ["
			if name == "bad.env" {
				body = "key=\"unterminated"
			}
			require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
			for _, flag := range []string{"--env-file", "--input-file", "--secret-file", "--var-file"} {
				err := run(flag + "=" + file)
				require.ErrorContains(t, err, name, flag)
				require.NotContains(t, err.Error(), body)
			}
		}
	})
}
