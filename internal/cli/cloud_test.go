package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/oimiragieo/gotcontext-actions/internal/cloud"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

func cloudCommand(t *testing.T, args ...string) (*cobra.Command, *Input) {
	t.Helper()
	input := &Input{}
	cmd := createRootCommand(context.Background(), input, "0.0.0-test")
	require.NoError(t, cmd.ParseFlags(args))
	return cmd, input
}

func TestCloudModeFlags(t *testing.T) {
	cmd, input := cloudCommand(t, "--cloud=gcp", "--cloud-max-machines=4")
	_, err := cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.ErrorContains(t, err, "--cloud-max-machines")

	cmd, input = cloudCommand(t, "--cloud=gcp", "--cloud-retries=-1")
	_, err = cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.ErrorContains(t, err, "--cloud-retries")

	// An invalid provider keeps a regression from contacting GitHub.
	cmd, input = cloudCommand(t, "--cloud=invalid", "--cloud-github=o/r", "--cloud-retries=0")
	require.ErrorContains(t, serveGitHub(t.Context(), cmd, input), "--cloud-retries")
}

func TestCloudDispatcherProject(t *testing.T) {
	_, input := cloudCommand(t, "--cloud=gcp", "--cloud-github=o/r", "--cloud-project=example-123", "--cloud-image=builds/runners")
	g, err := input.cloud.dispatcher(t.Context())
	require.NoError(t, err)
	input.cloud.project = "other"
	input.cloud.image = "other/image"
	require.Equal(t, "example-123", g.StateScope)
	first := g.NewProvider().(*cloud.GCPProvider)
	second := g.NewProvider().(*cloud.GCPProvider)
	require.NotSame(t, first, second)
	require.Equal(t, g.StateScope, second.Project)
	require.Equal(t, "builds/runners", first.Image)
	first.Image = ""
	require.Equal(t, "builds/runners", second.Image)
}

func TestCloudRunnerImage(t *testing.T) {
	_, input := cloudCommand(t, "--cloud=gcp", "--cloud-github=o/r", "--cloud-project=example-123", "--cloud-runner-image=example/runner:tools")
	g, err := input.cloud.dispatcher(t.Context())
	require.NoError(t, err)
	require.Equal(t, "example/runner:tools", g.RunnerImage)

	_, input = cloudCommand(t, "--cloud=runpod", "--cloud-github=o/r", "--cloud-runner-image=example/runner:tools")
	_, err = input.cloud.dispatcher(t.Context())
	require.ErrorContains(t, err, "--cloud-runner-image only applies to --cloud gcp")

	cmd, input := cloudCommand(t, "--cloud=gcp", "--cloud-runner-image=example/runner:tools")
	_, err = cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.ErrorContains(t, err, "--cloud-runner-image requires --cloud-github")
}

func TestCloudImageSelection(t *testing.T) {
	cmd, input := cloudCommand(t, "--cloud=gcp", "--cloud-image=builds/runners")
	options, err := cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.NoError(t, err)
	require.NotContains(t, strings.Join(options.Args, " "), "--cloud-image")
	provider, err := input.cloud.newProvider(nil)
	require.NoError(t, err)
	require.Equal(t, "builds/runners", provider.(*cloud.GCPProvider).Image)

	_, input = cloudCommand(t, "--cloud=runpod", "--cloud-image=builds/runners")
	_, err = input.cloud.newProvider(nil)
	require.ErrorContains(t, err, "--cloud-image only applies to --cloud gcp")
}

func TestCloudImageRejectedBeforeDispatch(t *testing.T) {
	for _, image := range []string{"runners", "/runners", "builds/", "builds/path/runners", "builds/my family"} {
		_, input := cloudCommand(t, "--cloud=gcp", "--cloud-github=o/r", "--cloud-project=example-123", "--cloud-image="+image)
		_, err := input.cloud.dispatcher(t.Context())
		assert.ErrorContains(t, err, "want project/family", image)
	}
}

func TestCloudFlagsExist(t *testing.T) {
	cmd, _ := cloudCommand(t)
	for name := range cloudFlags {
		assert.NotNil(t, cmd.Flags().Lookup(name), "cloudFlags lists --%s, which is not a flag", name)
	}
}

func TestCloudOptions(t *testing.T) {
	dir := t.TempDir()
	event := filepath.Join(dir, "event.json")
	require.NoError(t, os.WriteFile(event, []byte("{}"), 0o600))
	cmd, input := cloudCommand(t, "-C", dir, "--cloud=gcp", "-j", "build", "--matrix=os:linux", "--matrix=go:1",
		"-P", "ubuntu-latest=img", "-s", "TOKEN=s3cret", "-e", event, "--cloud-zone=z1", "--cloud-zone=z2")
	options, err := cloudOptions(cmd, input, workflowRun{eventName: "push", secrets: map[string]string{"TOKEN": "s3cret"}, envs: map[string]string{"GITHUB_RUN_ID": "42"}})
	require.NoError(t, err)

	assert.Equal(t, []string{"--", "push"}, options.Args[len(options.Args)-2:])
	assert.Equal(t, "42", options.RunID)
	for _, want := range []string{
		"--directory=repo", "--workflows=.github/workflows", "--job=build", "--matrix=os:linux", "--matrix=go:1",
		"--platform=ubuntu-latest=img", "--secret-file=../secrets.yml", "--eventpath=../event.json", "--use-new-action-cache",
	} {
		assert.Contains(t, options.Args, want)
	}
	assert.NotContains(t, strings.Join(options.Args, " "), "s3cret", "secrets must not be visible in process lists")
	assert.Equal(t, "TOKEN: s3cret\n", string(options.Files["secrets.yml"]))
	assert.Equal(t, []string{"z1", "z2"}, options.Machine.Zones)
}

func TestCloudRefusesUnsupportedFlags(t *testing.T) {
	cmd, input := cloudCommand(t, "--cloud=gcp", "--watch")
	_, err := cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.ErrorContains(t, err, "--watch")

	cmd, input = cloudCommand(t, "--cloud=gcp", "-W", "../elsewhere")
	_, err = cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.ErrorContains(t, err, "workflows inside")
}

func TestCloudKeepsTheDockerSocketChoice(t *testing.T) {
	cmd, input := cloudCommand(t, "--cloud=gcp", "--container-daemon-socket=-")
	options, err := cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.NoError(t, err)
	assert.Contains(t, options.Args, "--container-daemon-socket=-")

	cmd, input = cloudCommand(t, "--cloud=gcp", "--container-daemon-socket=/var/run/docker.sock")
	_, err = cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.Error(t, err)
}

func TestCloudRunPodRunsOnThePod(t *testing.T) {
	cmd, input := cloudCommand(t, "--cloud=runpod", "-P", "gpu=some/image")
	options, err := cloudOptions(cmd, input, workflowRun{eventName: "push"})
	require.NoError(t, err)
	assert.Contains(t, options.Args, "--platform=gpu=-self-hosted")
	assert.Contains(t, options.Args, "--platform=ubuntu-latest=-self-hosted")
}

func TestCloudRunPodRefusesDockerJobs(t *testing.T) {
	for name, job := range map[string]string{
		"container": "container: alpine\n    steps: [{run: true}]",
		"services":  "services: {db: {image: postgres}}\n    steps: [{run: true}]",
		"step":      "steps: [{uses: 'docker://alpine'}]",
		"action":    "steps: [{uses: 'docker/build-push-action@v6'}]",
		"command":   "steps: [{run: 'make deps && docker build -t x .'}]",
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "w.yml")
			require.NoError(t, os.WriteFile(file, []byte("on: push\njobs:\n  test:\n    runs-on: ubuntu-latest\n    "+job+"\n"), 0o600))
			planner, err := model.NewWorkflowPlanner(file, true, false)
			require.NoError(t, err)
			plan, err := planner.PlanEvent("push")
			require.NoError(t, err)
			_, err = (&cloudInput{provider: cloud.RunPod}).newProvider(plan)
			require.ErrorContains(t, err, "no Docker daemon")
			_, err = (&cloudInput{provider: cloud.GCP}).newProvider(plan)
			require.NoError(t, err)
		})
	}
}

func TestDockerCommandIgnoresOtherText(t *testing.T) {
	assert.False(t, dockerCommand.MatchString("echo docker build is not used here\ncat docs/docker.md"))
}

func TestCloudGitHubRefusesWhatItCannotUse(t *testing.T) {
	assert.Empty(t, needsDocker(nil), "serving GitHub has no plan to check")
	for _, args := range [][]string{
		{"--cloud-github=not-a-repo", "--cloud=gcp"},
		{"--cloud-github=o/r"},
		{"--cloud-github=o/r", "--cloud=gcp", "-j", "build"},
		{"--cloud-github=o/r", "--cloud=gcp", "--cloud-runner=x"},
		{"--cloud-github=o/r", "--cloud=gcp", "--cloud-pod-image=x"},
	} {
		cmd, input := cloudCommand(t, args...)
		assert.Error(t, serveGitHub(context.Background(), cmd, input), args)
	}
}

func TestCloudRunnerNeedsARelease(t *testing.T) {
	_, err := cloudRunner(context.Background(), filepath.Join(t.TempDir(), "missing"), "1.2.3")
	require.Error(t, err)
}
