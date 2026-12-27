package cli

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v3"

	"github.com/oimiragieo/gotcontext-actions/internal/artifactcache"
	"github.com/oimiragieo/gotcontext-actions/internal/cloud"
	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/gh"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

type cloudInput struct {
	provider    string
	machine     string
	zones       []string
	project     string
	podImage    string
	image       string
	diskGB      int
	maxDuration time.Duration
	retries     int
	runner      string
	runnerImage string
	github      string
	maxMachines int
}

func (c *cloudInput) addFlags(flags *pflag.FlagSet) {
	flags.StringVar(&c.provider, "cloud", "", "Run on a new cloud machine and delete it afterwards: gcp (spot VM) or runpod (pod, no Docker inside)")
	flags.StringVar(&c.machine, "cloud-machine", "", "Machine type. gcp: default e2-standard-4. runpod: <cpu flavor>-<vCPUs> or a GPU ID, default cpu3g-4")
	flags.StringArrayVar(&c.zones, "cloud-zone", nil, "Zone (gcp) or data center ID (runpod). Repeat it to allow several")
	flags.StringVar(&c.project, "cloud-project", "", "Google Cloud project. Defaults to the gcloud project")
	flags.StringVar(&c.image, "cloud-image", "", "Linux boot image for gcp as project/family, built from Container-Optimized OS. Defaults to cos-cloud/cos-stable")
	flags.StringVar(&c.podImage, "cloud-pod-image", "", "Image for the runpod pod, it must contain sshd. Defaults to "+cloud.RunPodImage)
	flags.IntVar(&c.diskGB, "cloud-disk", 0, "Disk size in GB. 0 uses the provider default")
	flags.DurationVar(&c.maxDuration, "cloud-max-duration", time.Hour, "The provider deletes the machine after this time, even if this computer is offline")
	flags.StringVar(&c.github, "cloud-github", "", "Serve a GitHub repository (owner/name): start a machine with GitHub's own runner for each queued job that has runs-on: [self-hosted, gotcontext-actions, <cloud>]")
	flags.IntVar(&c.retries, "cloud-retries", 0, "Start the workflow again on a new machine this many times when the machine is lost, for example a reclaimed spot VM. Steps that already ran, such as a deployment, run again")
	flags.IntVar(&c.maxMachines, "cloud-max-machines", 4, "With --cloud-github, the most machines that run at the same time")
	flags.StringVar(&c.runnerImage, "cloud-runner-image", "", "With --cloud-github on gcp, the Docker image of GitHub's runner for Linux jobs. Defaults to "+cloud.RunnerImage)
	flags.StringVar(&c.runner, "cloud-runner", "", "linux/amd64 build of this program to upload. Defaults to this program on linux/amd64, otherwise to the release of the same version")
}

type cloudFlag int

const (
	// cloudForward flags are passed to the runner on the machine unchanged.
	cloudForward cloudFlag = iota + 1
	// cloudHandled flags are resolved here, or have no meaning on a machine that is deleted.
	cloudHandled
)

// cloudFlags decides what happens to each flag the user set. A flag that is
// not listed is refused, so a new flag cannot be dropped silently.
var cloudFlags = map[string]cloudFlag{
	"job":                                cloudForward,
	"matrix":                             cloudForward,
	"pull":                               cloudForward,
	"rebuild":                            cloudForward,
	"defaultbranch":                      cloudForward,
	"remote-name":                        cloudForward,
	"privileged":                         cloudForward,
	"userns":                             cloudForward,
	"use-gitignore":                      cloudForward,
	"container-cap-add":                  cloudForward,
	"container-cap-drop":                 cloudForward,
	"container-architecture":             cloudForward,
	"container-options":                  cloudForward,
	"container-options-policy":           cloudForward,
	"actor":                              cloudForward,
	"no-recurse":                         cloudForward,
	"strict":                             cloudForward,
	"strict-platforms":                   cloudForward,
	"verbose":                            cloudForward,
	"json":                               cloudForward,
	"quiet":                              cloudForward,
	"log-prefix-job-id":                  cloudForward,
	"insecure-secrets":                   cloudForward,
	"github-instance":                    cloudForward,
	"replace-ghe-action-with-github-com": cloudForward,
	"no-artifact-server":                 cloudForward,
	"no-cache-server":                    cloudForward,
	"no-skip-checkout":                   cloudForward,
	"oidc-mock":                          cloudForward,
	"network":                            cloudForward,
	"use-new-action-cache":               cloudForward,
	"concurrent-jobs":                    cloudForward,

	"cloud":                   cloudHandled,
	"cloud-machine":           cloudHandled,
	"cloud-zone":              cloudHandled,
	"cloud-project":           cloudHandled,
	"cloud-pod-image":         cloudHandled,
	"cloud-image":             cloudHandled,
	"cloud-disk":              cloudHandled,
	"cloud-max-duration":      cloudHandled,
	"cloud-runner":            cloudHandled,
	"cloud-runner-image":      cloudHandled,
	"cloud-github":            cloudHandled,
	"cloud-retries":           cloudHandled,
	"cloud-max-machines":      cloudHandled,
	"directory":               cloudHandled,
	"workflows":               cloudHandled,
	"eventpath":               cloudHandled,
	"detect-event":            cloudHandled,
	"platform":                cloudHandled,
	"secret":                  cloudHandled,
	"secret-file":             cloudHandled,
	"var":                     cloudHandled,
	"var-file":                cloudHandled,
	"env":                     cloudHandled,
	"env-file":                cloudHandled,
	"input":                   cloudHandled,
	"input-file":              cloudHandled,
	"env-secret-file":         cloudHandled,
	"env-var-file":            cloudHandled,
	"artifact-server-path":    cloudHandled,
	"artifact-server-addr":    cloudHandled,
	"artifact-server-port":    cloudHandled,
	"cache-server-path":       cloudHandled,
	"cache-server-addr":       cloudHandled,
	"cache-server-port":       cloudHandled,
	"action-cache-path":       cloudHandled,
	"container-daemon-socket": cloudHandled,
	"reuse":                   cloudHandled,
	"rm":                      cloudHandled,
	"bind":                    cloudHandled,
	trustProjectActrcFlag:     cloudHandled,
}

func runInCloud(ctx context.Context, cmd *cobra.Command, input *Input, run workflowRun) error {
	// One Ctrl+C has to stop the run and start the teardown.
	ctx, cancel := common.EarlyCancelContext(ctx)
	defer cancel()

	options, err := cloudOptions(cmd, input, run)
	if err != nil {
		return err
	}
	if options.Provider, err = input.cloud.newProvider(run.plan); err != nil {
		return err
	}
	if options.RunnerPath, err = cloudRunner(ctx, input.cloud.runner, cmd.Version); err != nil {
		return err
	}
	if !input.noCacheServer && run.envs["ACTIONS_CACHE_URL"] == "" && input.cloud.github == "" {
		// One store per project directory, apart from the store of local runs:
		// workflow code on the machine can replace what is in it. The directory
		// is the key because the project cannot choose it.
		workdir, err := filepath.Abs(options.Workdir)
		if err != nil {
			return err
		}
		store := filepath.Join(input.cacheServerPath, "cloud", fmt.Sprintf("%x", sha256.Sum256([]byte(workdir)))[:16])
		options.Cache = func(url string) (string, []string, func(), error) {
			handler, err := artifactcache.StartHandler(store, url, "127.0.0.1", 0, common.Logger(ctx))
			if err != nil {
				return "", nil, nil, err
			}
			args := []string{"--env=ACTIONS_CACHE_URL=" + handler.ExternalURL() + "/"}
			return fmt.Sprintf("127.0.0.1:%d", handler.GetActualPort()), args, func() { _ = handler.Close() }, nil
		}
	}
	return cloud.Run(ctx, options)
}

var githubRepo = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// serveGitHub starts machines for a repository's queued jobs until it is interrupted.
func serveGitHub(ctx context.Context, cmd *cobra.Command, input *Input) error {
	ctx, cancel := common.EarlyCancelContext(ctx)
	defer cancel()

	c := &input.cloud
	if !githubRepo.MatchString(c.github) {
		return fmt.Errorf("invalid --cloud-github %q, expected owner/name", c.github)
	}
	var refused []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		if !strings.HasPrefix(f.Name, "cloud") && f.Name != "verbose" && f.Name != "quiet" && f.Name != "json" {
			refused = append(refused, "--"+f.Name)
		}
	})
	if len(refused) > 0 || len(cmd.Flags().Args()) > 0 {
		return fmt.Errorf("--cloud-github runs the jobs GitHub queues, so it takes no event and none of: %s", strings.Join(refused, ", "))
	}
	if cmd.Flags().Changed("cloud-retries") {
		return errors.New("--cloud-retries applies to one-shot runs, not --cloud-github")
	}
	if c.runner != "" {
		return errors.New("--cloud-runner does not apply to --cloud-github, which uses GitHub's own runner")
	}
	dispatcher, err := c.dispatcher(ctx)
	if err != nil {
		return err
	}
	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		if token, err = gh.GetToken(ctx, ""); err != nil {
			return fmt.Errorf("--cloud-github needs GITHUB_TOKEN, or a login in the gh CLI, with admin access to %s: %w", c.github, err)
		}
	}
	dispatcher.Token = token
	return dispatcher.Serve(ctx)
}

func (c *cloudInput) dispatcher(ctx context.Context) (*cloud.GitHubRunner, error) {
	if c.runnerImage != "" && c.provider != cloud.GCP {
		return nil, errors.New("--cloud-runner-image only applies to --cloud gcp")
	}
	provider, err := c.newProvider(nil)
	if err != nil {
		return nil, err
	}
	g := &cloud.GitHubRunner{
		Repo:        c.github,
		Kind:        c.provider,
		Machine:     cloud.Machine{Type: c.machine, Zones: c.zones, DiskGB: c.diskGB, MaxDuration: c.maxDuration},
		MaxMachines: c.maxMachines,
		RunnerImage: c.runnerImage,
		StateFile:   filepath.Join(CacheHomeDir, "gotcontext-actions", "cloud", strings.ReplaceAll(c.github, "/", "_")+"."+c.provider),
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
	}
	// Resolve provider defaults once so cleanup uses the provisioning project.
	switch p := provider.(type) {
	case *cloud.GCPProvider:
		project, err := p.ResolveProject(ctx)
		if err != nil {
			return nil, err
		}
		g.StateScope = project
		g.NewProvider = func() cloud.Provider { return &cloud.GCPProvider{Project: project, Image: p.Image} }
	case *cloud.RunPodProvider:
		g.NewProvider = func() cloud.Provider { pod := *p; return &pod }
	}
	return g, nil
}

func (c *cloudInput) newProvider(plan *model.Plan) (cloud.Provider, error) {
	switch c.provider {
	case cloud.GCP:
		if c.podImage != "" {
			return nil, errors.New("--cloud-pod-image only applies to --cloud runpod")
		}
		g := &cloud.GCPProvider{Project: c.project, Image: c.image}
		// Reject malformed overrides before a dispatcher registers a runner or spends an attempt.
		if _, _, err := g.LinuxImage(); err != nil {
			return nil, err
		}
		return g, nil
	case cloud.RunPod:
		if c.image != "" {
			return nil, errors.New("--cloud-image only applies to --cloud gcp")
		}
		if c.project != "" {
			return nil, errors.New("--cloud-project only applies to --cloud gcp")
		}
		if reason := needsDocker(plan); reason != "" {
			return nil, fmt.Errorf("%s, and a Runpod pod has no Docker daemon; use --cloud gcp", reason)
		}
		key, err := cloud.RunPodAPIKey()
		if err != nil {
			return nil, err
		}
		return &cloud.RunPodProvider{APIKey: key, Image: c.podImage}, nil
	}
	return nil, fmt.Errorf("unknown cloud %q, use %s or %s", c.provider, cloud.GCP, cloud.RunPod)
}

// dockerCommand matches docker used as a command, not as a word in other text.
var dockerCommand = regexp.MustCompile(`(?m)(^|[;&|(]|\bsudo)\s*docker(-compose)?\s+(build|buildx|compose|run|push|pull|login|up)\b`)

// needsDocker names the first job that cannot run without Docker. Actions
// that use Docker internally are only known once they are downloaded, so
// those still fail during the run.
func needsDocker(plan *model.Plan) string {
	if plan == nil {
		return ""
	}
	for _, stage := range plan.Stages {
		for _, run := range stage.Runs {
			job := run.Job()
			if job.Container() != nil {
				return fmt.Sprintf("job %q runs in a container", run.JobID)
			}
			if len(job.Services) > 0 {
				return fmt.Sprintf("job %q uses service containers", run.JobID)
			}
			for _, step := range job.Steps {
				if step == nil {
					continue
				}
				if strings.HasPrefix(step.Uses, "docker://") || strings.HasPrefix(step.Uses, "docker/") {
					return fmt.Sprintf("job %q uses %s", run.JobID, step.Uses)
				}
				if dockerCommand.MatchString(step.Run) {
					return fmt.Sprintf("job %q runs a docker command", run.JobID)
				}
			}
		}
	}
	return ""
}

var releaseVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

// cloudRunner returns the runner to upload, or "" when the machine can
// install the release. It checks that here, before a machine costs money.
func cloudRunner(ctx context.Context, path, version string) (string, error) {
	if path != "" {
		_, err := os.Stat(path)
		return path, err
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return os.Executable()
	}
	missing := fmt.Errorf("version %s has no published release to install on the cloud machine. "+
		"Build one with GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o runner-linux ./cmd/gotcontext-actions and pass --cloud-runner runner-linux", version)
	if !releaseVersion.MatchString(version) {
		return "", missing
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, cloud.ReleaseURL(version), nil)
	if err != nil {
		return "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", missing
	}
	return "", nil
}

// cloudOptions turns the local command line into one for the machine. Values
// go into uploaded files, not arguments, so they do not show up in process lists.
func cloudOptions(cmd *cobra.Command, input *Input, run workflowRun) (cloud.Options, error) {
	if cmd.Flags().Changed("cloud-max-machines") {
		return cloud.Options{}, errors.New("--cloud-max-machines requires --cloud-github")
	}
	if input.cloud.runnerImage != "" {
		return cloud.Options{}, errors.New("--cloud-runner-image requires --cloud-github")
	}
	if input.cloud.retries < 0 {
		return cloud.Options{}, errors.New("--cloud-retries must be non-negative")
	}
	workdir := input.Workdir()
	workflows, err := filepath.Rel(workdir, input.WorkflowsPath())
	if err != nil || !filepath.IsLocal(workflows) {
		return cloud.Options{}, fmt.Errorf("--cloud needs the workflows inside %s, which is what gets uploaded", workdir)
	}
	socket, err := input.cloud.daemonSocket(input.containerDaemonSocket)
	if err != nil {
		return cloud.Options{}, err
	}
	args := []string{"--directory=repo", "--workflows=" + filepath.ToSlash(workflows), "--container-daemon-socket=" + socket}

	forwarded, err := cloudForwardedArgs(cmd)
	if err != nil {
		return cloud.Options{}, err
	}
	args = append(args, forwarded...)
	if !cmd.Flags().Changed("use-new-action-cache") {
		// A new machine has no actions yet, and this fetches one commit of each instead of its history.
		args = append(args, "--use-new-action-cache")
	}
	args = append(args, input.cloud.platformArgs(input)...)

	files := map[string][]byte{}
	for _, values := range []struct {
		flag, name string
		values     map[string]string
	}{
		{"--secret-file", "secrets.yml", run.secrets},
		{"--var-file", "vars.yml", run.vars},
		{"--env-file", "env.yml", run.envs},
		{"--input-file", "inputs.yml", run.inputs},
	} {
		if files[values.name], err = yaml.Marshal(values.values); err != nil {
			return cloud.Options{}, err
		}
		// Relative to --directory.
		args = append(args, values.flag+"=../"+values.name)
	}
	if input.eventPath != "" {
		files["event.json"] = run.eventData
		if run.eventData == nil {
			if files["event.json"], err = os.ReadFile(input.EventPath()); err != nil {
				return cloud.Options{}, err
			}
		}
		args = append(args, "--eventpath=../event.json")
	}
	for flag, specs := range map[string][]string{"env-secret-file": input.environmentSecrets, "env-var-file": input.environmentVars} {
		for i, spec := range specs {
			environment, path, ok := strings.Cut(spec, "=")
			if !ok {
				return cloud.Options{}, fmt.Errorf("invalid --%s %q, expected name=path", flag, spec)
			}
			name := fmt.Sprintf("%s-%d", flag, i)
			if files[name], err = os.ReadFile(path); err != nil {
				return cloud.Options{}, err
			}
			// Relative to the process, unlike the files above.
			args = append(args, fmt.Sprintf("--%s=%s=%s", flag, environment, name))
		}
	}

	artifactDir := ""
	if !input.noArtifactServer {
		args = append(args, "--artifact-server-path=artifacts")
		if artifactDir = input.artifactServerPath; artifactDir == "" {
			artifactDir = filepath.Join(CacheHomeDir, "artifacts")
		}
	}
	// Last and after "--": the name can come from a workflow file, and must not be read as a flag.
	args = append(args, "--", run.eventName)
	return cloud.Options{
		Machine: cloud.Machine{
			Type:        input.cloud.machine,
			Zones:       input.cloud.zones,
			DiskGB:      input.cloud.diskGB,
			MaxDuration: input.cloud.maxDuration,
		},
		Workdir:     workdir,
		NoGitIgnore: !input.useGitIgnore,
		Retries:     input.cloud.retries,
		Files:       files,
		Version:     cmd.Version,
		Args:        args,
		ArtifactDir: artifactDir,
		RunID:       run.envs["GITHUB_RUN_ID"],
		Stdout:      os.Stdout,
		Stderr:      os.Stderr,
	}, nil
}

func cloudForwardedArgs(cmd *cobra.Command) ([]string, error) {
	var args, refused []string
	cmd.Flags().Visit(func(f *pflag.Flag) {
		switch cloudFlags[f.Name] {
		case cloudHandled:
		case cloudForward:
			if list, ok := f.Value.(pflag.SliceValue); ok {
				for _, value := range list.GetSlice() {
					args = append(args, "--"+f.Name+"="+value)
				}
				return
			}
			args = append(args, "--"+f.Name+"="+f.Value.String())
		default:
			refused = append(refused, "--"+f.Name)
		}
	})
	if len(refused) > 0 {
		return nil, fmt.Errorf("not supported together with --cloud: %s", strings.Join(refused, ", "))
	}
	return args, nil
}

// platformArgs maps every known label to the pod itself on Runpod, which has
// no Docker to run images with.
func (c *cloudInput) platformArgs(input *Input) []string {
	var args []string
	if c.provider != cloud.RunPod {
		for _, platform := range input.platforms {
			args = append(args, "--platform="+platform)
		}
		return args
	}
	for label := range input.newPlatforms() {
		args = append(args, "--platform="+label+"="+common.HostPlatformImage)
	}
	slices.Sort(args)
	return args
}

// daemonSocket keeps the user's choice not to mount the Docker socket into
// job containers. A socket path would name a file on this computer.
func (c *cloudInput) daemonSocket(requested string) (string, error) {
	if c.provider == cloud.RunPod || requested == "-" {
		return "-", nil
	}
	if requested != "" {
		return "", errors.New("--container-daemon-socket names a socket on this computer; with --cloud only - is supported")
	}
	return "", nil
}
