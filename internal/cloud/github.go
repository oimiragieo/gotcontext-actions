package cloud

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
)

const (
	githubAPI = "https://api.github.com"
	// RunnerImage is GitHub's own runner image, the default on machines that have Docker.
	RunnerImage = "ghcr.io/actions/actions-runner:2.339.1@sha256:c42d2486c3e48af611257202bf1616cceaa916d5b56d5a1c84a5a138d206e84f"
	// A job gets at most this many machines.
	githubAttempts = 3
)

var githubPollDelay = 15 * time.Second

// The scripts below are shell, JavaScript and PowerShell, which indent with spaces.
// editorconfig-checker-disable

// githubHook makes the runner refuse a job of a pull request from a fork,
// before any step runs. GitHub picks the job for a runner by labels alone, so
// this cannot be decided when the machine is started. It fails closed: on any
// doubt it kills the runner, which ends the machine's script and so the machine.
const githubHook = `cat > job-started.sh <<'HOOK'
#!/bin/bash
set +e +o pipefail
# Not the node*_alpine builds, which do not run here.
node=$(ls -d "$(dirname "$0")"/externals/node[0-9][0-9]/bin/node | tail -n 1)
"$node" -e '
const e = JSON.parse(require("fs").readFileSync(process.env.GITHUB_EVENT_PATH, "utf8"));
const head = e.pull_request && e.pull_request.head && e.pull_request.head.repo;
if (e.pull_request && (!head || head.full_name.toLowerCase() !== process.env.GITHUB_REPOSITORY.toLowerCase())) {
  console.error("gotcontext-actions: pull requests from forks do not run on these machines");
  process.exit(1);
}' && exit 0
# A failed hook only fails its own step, and a step with "if: always()" would
# still run. Stop the runner, so that nothing of the job runs.
for p in /proc/[0-9]*; do
  case "$(tr '\0' ' ' < "$p/cmdline" 2>/dev/null)" in *bin/Runner.*) kill -KILL "${p#/proc/}" ;; esac
done
sleep 60
exit 1
HOOK
chmod +x job-started.sh
export ACTIONS_RUNNER_HOOK_JOB_STARTED="$PWD/job-started.sh"
`

// gcpRunnerScript runs GitHub's runner in its image. The runner directory has
// the same path on the host, so that job and service containers, which the
// host's Docker starts, can mount it. It shares the host's network: the runner
// publishes the ports of a job's services on the host, and steps reach them at localhost.
func gcpRunnerScript(image string) string {
	return `mkdir -p r; cd r
` + githubHook + `export HOME="$PWD" ACTIONS_RUNNER_INPUT_JITCONFIG="$(cat ../jitconfig)"
rm ../jitconfig
exec docker run --quiet --rm --network host --user root -e RUNNER_ALLOW_RUNASROOT=1 -e ACTIONS_RUNNER_INPUT_JITCONFIG \
  -e ACTIONS_RUNNER_PRINT_LOG_TO_STDOUT=false -e ACTIONS_RUNNER_HOOK_JOB_STARTED \
  -v /var/run/docker.sock:/var/run/docker.sock -v "$PWD:$PWD" -w "$PWD" ` + quote(image) + ` \
  sh -c 'cp -a /home/runner/. . && exec ./run.sh'`
}

// runpodRunnerScript runs GitHub's runner directly in the pod, which has no Docker.
const runpodRunnerScript = `mkdir -p r; cd r
curl -fsSL %s | tar xz
` + githubHook + `# The default pod image has no ICU library, which the runner otherwise requires.
export RUNNER_ALLOW_RUNASROOT=1 DOTNET_SYSTEM_GLOBALIZATION_INVARIANT=1 ACTIONS_RUNNER_INPUT_JITCONFIG="$(cat ../jitconfig)"
rm ../jitconfig
exec ./run.sh`

// windowsRunnerScript is PowerShell. Its hook follows githubHook: it lets a
// job through only when the event is readable and is not a pull request of
// another repository.
const windowsRunnerScript = `$ProgressPreference = 'SilentlyContinue'
New-Item -ItemType Directory -Force r | Out-Null
Set-Location r
curl.exe -fsSL -o r.zip %s
if ($LASTEXITCODE) { exit $LASTEXITCODE }
tar.exe -xf r.zip
Remove-Item r.zip
Set-Content -Path job-started.ps1 -Value @'
$ErrorActionPreference = 'Stop'
try {
  $e = Get-Content -Raw -LiteralPath $env:GITHUB_EVENT_PATH | ConvertFrom-Json
  if (-not $e) { throw 'no event' }
  $pr = $e.pull_request
  if (-not $pr) { exit 0 }
  if ($pr.head.repo.full_name -and $pr.head.repo.full_name -ieq $env:GITHUB_REPOSITORY) { exit 0 }
  Write-Host 'gotcontext-actions: pull requests from forks do not run on these machines'
} catch {}
Get-Process | Where-Object { $_.ProcessName -like 'Runner.*' } | Stop-Process -Force
Start-Sleep 60
exit 1
'@
$env:ACTIONS_RUNNER_HOOK_JOB_STARTED = "$PWD\job-started.ps1"
$env:ACTIONS_RUNNER_INPUT_JITCONFIG = Get-Content -Raw ..\jitconfig
Remove-Item ..\jitconfig
& .\run.cmd
exit $LASTEXITCODE
`

// editorconfig-checker-enable

// GitHubRunner starts a machine with GitHub's own runner for each queued job
// of a repository, and deletes the machine when the job is over.
type GitHubRunner struct {
	Repo        string          // owner/name
	Token       string          // needs admin access to the repository
	Kind        string          // GCP or RunPod, also the label that selects it
	NewProvider func() Provider // called once per machine
	Machine     Machine
	MaxMachines int
	RunnerImage string // image of GitHub's runner on gcp Linux machines, empty for RunnerImage
	// StateFile is the legacy machine list. Its .db sibling stores durable
	// state per repository, provider and account or project.
	StateFile  string
	StateScope string
	Stdout     io.Writer
	Stderr     io.Writer

	url    string // overridden in tests
	script string // overridden in tests
}

type githubJob struct {
	RunID      int64     `json:"run_id"`
	RunnerID   int64     `json:"runner_id"`
	CreatedAt  time.Time `json:"created_at"`
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	Labels     []string  `json:"labels"`
}

// Labels are the runs-on labels a job needs to be picked up.
func (g *GitHubRunner) Labels() []string {
	return g.labels(false)
}

func (g *GitHubRunner) labels(windows bool) []string {
	system := "linux"
	if windows {
		system = "windows"
	}
	return []string{"self-hosted", system, "x64", Label, g.Kind}
}

// isWindows reports whether a job asks for a Windows machine, which only gcp has.
func isWindows(labels []string) bool {
	return slices.ContainsFunc(labels, func(label string) bool { return strings.EqualFold(label, "windows") })
}

// wants reports whether a job asks for this tool and for nothing it lacks.
func (g *GitHubRunner) wants(labels []string) bool {
	windows := isWindows(labels)
	if windows && g.Kind != GCP {
		return false
	}
	own := g.labels(windows)
	asked := false
	for _, label := range labels {
		label = strings.ToLower(label)
		if !slices.Contains(own, label) {
			return false
		}
		asked = asked || label == Label
	}
	return asked
}

// Serve runs until ctx is cancelled, then waits for the machines to be deleted.
func (g *GitHubRunner) Serve(ctx context.Context) (result error) {
	if g.MaxMachines < 1 {
		return fmt.Errorf("the maximum number of machines must be at least 1, got %d", g.MaxMachines)
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	logger := common.Logger(ctx).WithFields(logrus.Fields{"repo": g.Repo, "provider": g.Kind})
	var cleanupErr error
	state, err := g.openState()
	if err != nil {
		return fmt.Errorf("open dispatcher state: %w", err)
	}
	defer func() { result = errors.Join(result, state.close()) }()
	names, err := state.tracked()
	if err != nil {
		return fmt.Errorf("read dispatcher state: %w", err)
	}
	logger.WithFields(logrus.Fields{"event": "cloud_recovery", "outstanding": len(names)}).Info("Dispatcher recovery")
	for _, name := range names {
		logger.Warnf("Deleting cloud machine %s, which an earlier run of this command left behind", name)
		if err := g.NewProvider().Delete(ctx, name); err != nil {
			cleanupErr = errors.Join(cleanupErr, fmt.Errorf("%w: %s: %w", errStillBilling, name, err))
			continue
		}
		cleanupErr = errors.Join(cleanupErr, state.track(name, false))
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	logger.Infof("\u2601  Waiting for jobs of %s with runs-on: [%s]", g.Repo, strings.Join([]string{"self-hosted", Label, g.Kind}, ", "))

	machines, err := state.attempts()
	if err != nil {
		return fmt.Errorf("read job attempts: %w", err)
	}
	d := jobDispatcher{
		runner: g, state: state, logger: logger, stop: stop,
		running: make(map[*githubJob]int64), machines: machines,
	}
	var wg sync.WaitGroup
	for {
		jobs, assigned, err := g.queuedJobs(ctx)
		d.logQueue(ctx, jobs, err)
		if err == nil && ctx.Err() == nil {
			if err := d.forgetCompleted(ctx, jobs); err != nil {
				stop()
				wg.Wait()
				return errors.Join(d.cleanupErr, err)
			}
		}
		for _, job := range d.uncovered(jobs, assigned) {
			if attempt := d.admit(ctx, &job); attempt != 0 {
				wg.Go(func() { d.run(ctx, &job, attempt) })
			}
		}
		if sleep(ctx, githubPollDelay) != nil {
			wg.Wait()
			return d.cleanupErr
		}
	}
}

type jobDispatcher struct {
	runner *GitHubRunner
	state  *dispatcherState
	logger *logrus.Entry
	stop   context.CancelFunc

	// mu protects the queue snapshot, maps and cleanupErr.
	mu         sync.Mutex
	queued     []githubJob
	running    map[*githubJob]int64 // attempt to actual job ID, zero until assigned
	machines   map[int64]int
	cleanupErr error
}

func (d *jobDispatcher) logQueue(ctx context.Context, jobs []githubJob, err error) {
	var oldest time.Time
	for _, job := range jobs {
		if !job.CreatedAt.IsZero() && (oldest.IsZero() || job.CreatedAt.Before(oldest)) {
			oldest = job.CreatedAt
		}
	}
	d.mu.Lock()
	active := len(d.running)
	d.mu.Unlock()
	fields := logrus.Fields{"event": "cloud_queue", "queued": len(jobs), "active": active, "partial": err != nil}
	if !oldest.IsZero() {
		fields["oldest_ms"] = max(0, time.Since(oldest).Milliseconds())
	}
	d.logger.WithFields(fields).Debug("Dispatcher queue")
	if err != nil && ctx.Err() == nil {
		d.logger.Warnf("Could not list queued jobs: %v", err)
	}
}

// A transient absence never resets a budget. Check at most one
// inactive job per poll, outside the lock, for confirmed completion.
func (d *jobDispatcher) forgetCompleted(ctx context.Context, jobs []githubJob) error {
	queued := make(map[int64]bool, len(jobs))
	for _, job := range jobs {
		queued[job.ID] = true
	}
	var candidate int64
	d.mu.Lock()
	for job, actual := range d.running {
		queued[job.ID] = true
		queued[actual] = true
	}
	for id := range d.machines {
		if !queued[id] {
			candidate = id
			break
		}
	}
	d.mu.Unlock()
	var status githubJob
	if candidate != 0 && d.runner.call(ctx, http.MethodGet, fmt.Sprintf("/actions/jobs/%d", candidate), nil, &status) == nil && status.Status == "completed" {
		if err := d.state.forget(candidate); err != nil {
			return fmt.Errorf("forget job %d: %w", candidate, err)
		}
		d.mu.Lock()
		delete(d.machines, candidate)
		d.mu.Unlock()
	}
	return nil
}

// GitHub assigns work by label. A runner that took another job still
// uses a machine slot, but cannot pick up a second job.
func (d *jobDispatcher) uncovered(jobs []githubJob, assigned map[int64]int64) []githubJob {
	d.mu.Lock()
	defer d.mu.Unlock()

	// The filters below reuse the input slice. Idle runners need the last queue.
	d.queued = slices.Clone(jobs)
	busy := make(map[int64]int64, len(assigned))
	for id, runnerID := range assigned {
		if runnerID != 0 {
			busy[runnerID] = id
		}
	}
	covered := make(map[int64]bool, len(d.running))
	displaced := make(map[int64]bool)
	for job, actual := range d.running {
		if actual == 0 {
			actual = busy[job.RunnerID]
			d.running[job] = actual
		}
		if actual != 0 {
			covered[actual] = true
			displaced[job.ID] = true
		}
	}
	// Only a confirmed handoff frees another runner. A missing page
	// cannot prove availability or undo a previous assignment.
	spare := map[string]int{}
	for job, actual := range d.running {
		if actual == 0 {
			if covered[job.ID] || assigned[job.ID] != 0 {
				spare[cmp.Or(requestedOS(job.Labels), "linux")]++
			}
			covered[job.ID] = true
		}
	}
	// Match OS requirements first. Generic jobs can use either kind of spare.
	jobs = slices.DeleteFunc(jobs, func(job githubJob) bool {
		if covered[job.ID] || !d.runner.wants(job.Labels) {
			return true
		}
		system := requestedOS(job.Labels)
		if !displaced[job.ID] || spare[system] == 0 {
			return false
		}
		spare[system]--
		return true
	})
	free := spare["linux"] + spare["windows"]
	return slices.DeleteFunc(jobs, func(job githubJob) bool {
		if free == 0 || !displaced[job.ID] || requestedOS(job.Labels) != "" {
			return false
		}
		free--
		return true
	})
}

func requestedOS(labels []string) string {
	for _, label := range labels {
		if strings.EqualFold(label, "windows") || strings.EqualFold(label, "linux") {
			return strings.ToLower(label)
		}
	}
	return ""
}

// admit reserves a worker slot. Only starting the machine spends an attempt.
func (d *jobDispatcher) admit(ctx context.Context, job *githubJob) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil || d.machines[job.ID] >= githubAttempts || len(d.running) >= d.runner.MaxMachines {
		return 0
	}
	job.RunnerID = 0
	d.running[job] = 0
	return d.machines[job.ID] + 1
}

func (d *jobDispatcher) run(ctx context.Context, job *githubJob, attempt int) {
	var machine string
	var started time.Time
	entry := d.logger.WithFields(logrus.Fields{"run_id": job.RunID, "job_id": job.ID, "attempt": attempt})
	err := d.runJob(ctx, *job, func(name string, runnerID int64) error {
		if err := d.state.reserve(name, job.ID, attempt); err != nil {
			return err
		}
		d.mu.Lock()
		d.machines[job.ID] = attempt
		job.RunnerID = runnerID
		d.mu.Unlock()
		machine = name
		started = time.Now()
		entry.WithFields(logrus.Fields{"event": "cloud_machine_start", "machine": machine}).Info("Starting cloud machine")
		return nil
	})
	if machine != "" {
		outcome := "finished"
		switch {
		case errors.Is(err, errStillBilling):
			outcome = "teardown_failed"
		case errors.Is(err, errDispatcherState):
			outcome = "state_failed"
		case errors.Is(err, context.Canceled):
			outcome = "canceled"
		case err != nil:
			outcome = "failed"
		}
		entry.WithFields(logrus.Fields{"event": "cloud_machine_finish", "machine": machine, "duration_ms": time.Since(started).Milliseconds(), "outcome": outcome}).Info("Cloud machine finished")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.running, job)
	if errors.Is(err, errStillBilling) || errors.Is(err, errDispatcherState) {
		// Never admit more work after losing track of a billable resource.
		d.cleanupErr = errors.Join(d.cleanupErr, err)
		d.stop()
	} else if err != nil && ctx.Err() == nil {
		d.logger.Errorf("Job %q (%d), machine %d of %d: %v", job.Name, job.ID, attempt, githubAttempts, err)
	}
}

var errDispatcherState = errors.New("persist dispatcher state")

func (d *jobDispatcher) runJob(ctx context.Context, job githubJob, reserve func(string, int64) error) error {
	g := d.runner
	logger := common.Logger(ctx)
	script := g.script
	windows := isWindows(job.Labels)
	switch {
	case script != "":
	case windows:
		url, err := g.runnerDownload(ctx, "win")
		if err != nil {
			return err
		}
		script = fmt.Sprintf(windowsRunnerScript, psQuote(url))
	case g.Kind == RunPod:
		url, err := g.runnerDownload(ctx, "linux")
		if err != nil {
			return err
		}
		script = fmt.Sprintf(runpodRunnerScript, quote(url))
	default:
		script = gcpRunnerScript(cmp.Or(g.RunnerImage, RunnerImage))
	}

	var jit struct {
		Runner struct {
			ID int64 `json:"id"`
		} `json:"runner"`
		Config string `json:"encoded_jit_config"`
	}
	err := g.call(ctx, http.MethodPost, "/actions/runners/generate-jitconfig", map[string]any{
		// Unique, because a dispatcher that was killed leaves its runner's name taken.
		"name":            fmt.Sprintf("gca-%d-%d", job.ID, time.Now().UnixNano()),
		"runner_group_id": 1,
		// All of them: GitHub does not add self-hosted to a runner registered this way.
		"labels": g.labels(windows),
	}, &jit)
	if err != nil {
		return fmt.Errorf("register a runner: %w", err)
	}
	runner := fmt.Sprintf("/actions/runners/%d", jit.Runner.ID)
	// GitHub removes a runner that ran a job. This removes one that never did.
	defer func() { _ = g.call(context.WithoutCancel(ctx), http.MethodDelete, runner, nil, nil) }()

	logger.Infof("\u2601  Starting a machine for job %q (%d)", job.Name, job.ID)
	runCtx, stop := context.WithCancel(ctx)
	var watcher sync.WaitGroup
	job.RunnerID = jit.Runner.ID
	watcher.Go(func() { d.stopWhenIdle(runCtx, stop, job, runner) })
	defer func() {
		stop()
		watcher.Wait()
	}()

	var machine string
	m := g.Machine
	m.Windows = windows
	err = Run(runCtx, Options{
		Provider: g.NewProvider(),
		Machine:  m,
		Files:    map[string][]byte{"jitconfig": []byte(jit.Config)},
		Script:   script,
		Started: func(name string) error {
			if err := reserve(name, jit.Runner.ID); err != nil {
				return fmt.Errorf("%w: %s: %w", errDispatcherState, name, err)
			}
			machine = name
			return nil
		},
		Stdout: g.Stdout,
		Stderr: g.Stderr,
	})
	// A machine that could not be deleted stays listed for the next start.
	if machine != "" && !errors.Is(err, errStillBilling) {
		if failure := d.state.track(machine, false); failure != nil {
			return errors.Join(err, fmt.Errorf("%w: %s: %w", errDispatcherState, machine, failure))
		}
	}
	return jobRunError(ctx, runCtx, err)
}

func jobRunError(ctx, runCtx context.Context, err error) error {
	// A late idle notification must not hide an already failed job.
	if ctx.Err() != nil || runCtx.Err() != context.Canceled {
		return err
	}
	if common.IsOnlyCancellation(err) {
		return nil
	}
	return err
}

func (d *jobDispatcher) canTakeAnother(planned githubJob) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, next := range d.queued {
		if next.ID == planned.ID || !d.runner.wants(next.Labels) {
			continue
		}
		if requestedOS(next.Labels) == "" || isWindows(next.Labels) == isWindows(planned.Labels) {
			return true
		}
	}
	return false
}

// stopWhenIdle stops the machine when its job is over without this runner
// having taken it: the job was cancelled, or another runner was faster.
func (d *jobDispatcher) stopWhenIdle(ctx context.Context, stop context.CancelFunc, planned githubJob, runner string) {
	g, jobID := d.runner, planned.ID
	var finished, allowHandoff bool
	for sleep(ctx, githubPollDelay) == nil {
		if !finished {
			var job githubJob
			if g.call(ctx, http.MethodGet, fmt.Sprintf("/actions/jobs/%d", jobID), nil, &job) != nil || job.Status != "completed" {
				continue
			}
			finished = true
			allowHandoff = job.Conclusion == "success" && job.RunnerID != 0 && job.RunnerID != planned.RunnerID
		}
		var state struct {
			Busy bool `json:"busy"`
		}
		err := g.call(ctx, http.MethodGet, runner, nil, &state)
		var status *githubError
		if errors.As(err, &status) && status.code == http.StatusNotFound {
			return // The runner ran a job and is finishing by itself.
		}
		if err != nil || state.Busy {
			continue
		}
		// If another runner took our job during startup, allow one poll for a queued match.
		if allowHandoff && d.canTakeAnother(planned) {
			allowHandoff = false
			continue
		}
		// GitHub can assign a job right after it answered "not busy", and refuses to
		// remove a runner that has one. So the machine stops only once its runner is gone.
		if g.call(ctx, http.MethodDelete, runner, nil, nil) == nil {
			common.Logger(ctx).Infof("\u2601  Job %d is over and its machine is idle", jobID)
			stop()
			return
		}
	}
}

// queuedJobs scans both run states. A run changing state between pages
// must not cause two machines to be allocated for one job.
func (g *GitHubRunner) queuedJobs(ctx context.Context) ([]githubJob, map[int64]int64, error) {
	assigned := make(map[int64]int64)
	var jobs []githubJob
	var failures error
	seenJobs := map[int64]bool{}
	seenRuns := map[int64]bool{}
	for _, status := range []string{"queued", "in_progress"} {
		for page := "/actions/runs?per_page=100&status=" + status; page != ""; {
			var runs struct {
				Runs []struct {
					ID   int64 `json:"id"`
					Head struct {
						Name string `json:"full_name"`
					} `json:"head_repository"`
				} `json:"workflow_runs"`
			}
			next, err := g.nextPage(ctx, page, &runs)
			if err != nil {
				failures = errors.Join(failures, err)
				break
			}
			page = next
			for _, run := range runs.Runs {
				if seenRuns[run.ID] || !strings.EqualFold(run.Head.Name, g.Repo) {
					continue
				}
				seenRuns[run.ID] = true
				for path := fmt.Sprintf("/actions/runs/%d/jobs?per_page=100", run.ID); path != ""; {
					var list struct {
						Jobs []githubJob `json:"jobs"`
					}
					next, err := g.nextPage(ctx, path, &list)
					if err != nil {
						failures = errors.Join(failures, err)
						break
					}
					path = next
					for _, job := range list.Jobs {
						if job.Status == "in_progress" {
							assigned[job.ID] = job.RunnerID
						}
						if job.Status == "queued" && !seenJobs[job.ID] {
							jobs = append(jobs, job)
							seenJobs[job.ID] = true
						}
					}
				}
			}
		}
	}
	jobs = slices.DeleteFunc(jobs, func(job githubJob) bool {
		_, started := assigned[job.ID]
		return started
	})
	return jobs, assigned, failures
}

// nextPage keeps the endpoint and filters fixed, advancing only the page
// number from GitHub's pagination link.
func (g *GitHubRunner) nextPage(ctx context.Context, path string, out any) (string, error) {
	var links string
	if err := g.request(ctx, http.MethodGet, path, nil, out, &links); err != nil {
		return "", err
	}
	for part := range strings.SplitSeq(links, ",") {
		target, rel, ok := strings.Cut(part, ";")
		if !ok || !strings.Contains(rel, `rel="next"`) {
			continue
		}
		u, err := url.Parse(strings.Trim(strings.TrimSpace(target), "<>"))
		if err != nil {
			return "", err
		}
		current, err := url.Parse(path)
		if err != nil {
			return "", err
		}
		query := current.Query()
		prev, _ := strconv.Atoi(query.Get("page"))
		next, err := strconv.Atoi(u.Query().Get("page"))
		if err != nil || next <= max(prev, 1) {
			return "", fmt.Errorf("GitHub pagination failed to advance for %s", path)
		}
		query.Set("page", strconv.Itoa(next))
		current.RawQuery = query.Encode()
		return current.String(), nil
	}
	return "", nil
}

func (g *GitHubRunner) runnerDownload(ctx context.Context, system string) (string, error) {
	var downloads []struct {
		OS   string `json:"os"`
		Arch string `json:"architecture"`
		URL  string `json:"download_url"`
	}
	if err := g.call(ctx, http.MethodGet, "/actions/runners/downloads", nil, &downloads); err != nil {
		return "", err
	}
	for _, d := range downloads {
		if d.OS == system && d.Arch == "x64" {
			return d.URL, nil
		}
	}
	return "", fmt.Errorf("GitHub lists no %s x64 runner download", system)
}

type githubError struct {
	code   int
	detail string
}

func (e *githubError) Error() string {
	return fmt.Sprintf("GitHub API: HTTP %d: %s", e.code, e.detail)
}

func (g *GitHubRunner) call(ctx context.Context, method, path string, in, out any) error {
	return g.request(ctx, method, path, in, out, nil)
}
func (g *GitHubRunner) request(ctx context.Context, method, path string, in, out any, links *string) error {
	base := g.url
	if base == "" {
		base = githubAPI
	}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+"/repos/"+g.Repo+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var problem struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(data, &problem)
		return &githubError{code: resp.StatusCode, detail: problem.Message}
	}
	if links != nil {
		*links = strings.Join(resp.Header.Values("Link"), ",")
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
