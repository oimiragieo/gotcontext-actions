package cloud

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDispatcherImage(t *testing.T) {
	require.Regexp(t, `^ghcr\.io/actions/actions-runner:[0-9]+\.[0-9]+\.[0-9]+@sha256:[0-9a-f]{64}$`, RunnerImage)
	script := gcpRunnerScript(RunnerImage)
	require.Contains(t, script, " "+quote(RunnerImage)+" ")
	require.Contains(t, script, " --network host ")
	require.Contains(t, gcpRunnerScript("example/runner:tools; false"), " 'example/runner:tools; false' ")
}

func TestGitHubRunnerWants(t *testing.T) {
	g := &GitHubRunner{Kind: GCP}
	assert.True(t, g.wants([]string{"self-hosted", "gotcontext-actions"}))
	assert.True(t, g.wants([]string{"Self-Hosted", "Linux", "X64", "gotcontext-actions", "gcp"}))
	assert.False(t, g.wants([]string{"ubuntu-latest"}))
	assert.False(t, g.wants([]string{"self-hosted"}), "other self-hosted runners' jobs are not ours")
	assert.False(t, g.wants([]string{"self-hosted", "gotcontext-actions", "runpod"}))
	assert.True(t, g.wants([]string{"self-hosted", "Windows", "gotcontext-actions", "gcp"}))
	assert.False(t, g.wants([]string{"self-hosted", "windows", "linux", "gotcontext-actions"}))
	assert.False(t, (&GitHubRunner{Kind: RunPod}).wants([]string{"self-hosted", "windows", "gotcontext-actions"}), "runpod has no Windows")
	assert.False(t, g.wants([]string{"self-hosted", "gotcontext-actions", "gpu"}))
}

type fakeGitHub struct {
	script     string
	jobOver    bool          // the job completes without this runner, as soon as the runner is registered
	staysQueue bool          // the job never leaves the queue
	stopAfter  time.Duration // the most time to serve; zero is no limit
	busyUntil  string        // GitHub refuses to remove the runner until this file exists
}

// serve runs Serve against a fake GitHub that has one job for this tool, one
// for GitHub's own runners and one from a fork. Unless the job stays queued,
// it serves until the job's runner is deleted.
func (f fakeGitHub) serve(t *testing.T) (p *fakeProvider, registrations int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake machine needs a POSIX shell")
	}
	oldDial, oldTeardown, oldPoll := dialRetryDelay, teardownRetryDelay, githubPollDelay
	defer func() { dialRetryDelay, teardownRetryDelay, githubPollDelay = oldDial, oldTeardown, oldPoll }()
	dialRetryDelay, teardownRetryDelay, githubPollDelay = 10*time.Millisecond, 10*time.Millisecond, 20*time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if f.stopAfter > 0 {
		time.AfterFunc(f.stopAfter, cancel)
	}
	var mu sync.Mutex
	status := "queued"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/actions/runs":
			if r.URL.Query().Get("status") == "queued" {
				_, _ = w.Write([]byte(`{"workflow_runs":[
					{"id":1,"head_repository":{"full_name":"o/r"}},
					{"id":2,"head_repository":{"full_name":"fork/r"}}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		case "GET /repos/o/r/actions/runs/1/jobs":
			_, _ = w.Write([]byte(`{"jobs":[
				{"id":10,"name":"ours","status":"` + status + `","labels":["self-hosted","gotcontext-actions"]},
				{"id":11,"name":"hosted","status":"queued","labels":["ubuntu-latest"]}]}`))
		case "POST /repos/o/r/actions/runners/generate-jitconfig":
			registrations++
			body, _ := io.ReadAll(r.Body)
			assert.Contains(t, string(body), `"self-hosted"`, "GitHub assigns no job to a runner without it")
			if f.jobOver {
				status = "completed"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"runner":{"id":7},"encoded_jit_config":"jit-secret"}`))
		case "GET /repos/o/r/actions/jobs/10":
			_, _ = w.Write([]byte(`{"id":10,"status":"` + status + `"}`))
		case "GET /repos/o/r/actions/runners/7":
			_, _ = w.Write([]byte(`{"id":7,"busy":false}`))
		case "DELETE /repos/o/r/actions/runners/7":
			if _, err := os.Stat(f.busyUntil); f.busyUntil != "" && err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			if !f.staysQueue {
				status = "completed"
				cancel()
			}
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	defer server.Close()

	p = &fakeProvider{t: t, root: filepath.Join(t.TempDir(), "root")}
	state := filepath.Join(t.TempDir(), "state", "machines")
	require.NoError(t, os.MkdirAll(filepath.Dir(state), 0o700))
	require.NoError(t, os.WriteFile(state, []byte("gca-left-behind"), 0o600))
	defer func() {
		assert.Equal(t, "gca-left-behind", p.deleted[0], "a machine left by a hard kill is deleted at the start")
		left, err := os.ReadFile(state)
		assert.NoError(t, err)
		assert.Empty(t, string(left), "no machine stays listed after a clean stop")
	}()
	g := &GitHubRunner{
		Repo: "o/r", Token: "token", Kind: GCP, MaxMachines: 1,
		NewProvider: func() Provider { return p },
		Machine:     Machine{MaxDuration: time.Minute},
		Stdout:      io.Discard, Stderr: io.Discard,
		url: server.URL, script: f.script, StateFile: state,
	}
	require.NoError(t, g.Serve(ctx))
	mu.Lock()
	defer mu.Unlock()
	return p, registrations
}

func TestGitHubRunnerRunsAQueuedJob(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	p, registrations := fakeGitHub{script: "cat jitconfig > " + quote(marker)}.serve(t)
	config, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "jit-secret", string(config))
	assert.Equal(t, 1, registrations, "jobs for GitHub's own runners and from forks get no machine")
	assert.Len(t, p.created, 1)
	assert.Equal(t, p.created, p.deleted[1:])
}

func TestGitHubRunnerStopsAnIdleMachine(t *testing.T) {
	start := time.Now()
	p, _ := fakeGitHub{script: "exec sleep 60", jobOver: true}.serve(t)
	assert.Less(t, time.Since(start), 30*time.Second, "a machine whose job was cancelled must not wait for its limit")
	assert.Len(t, p.created, 1)
	assert.Equal(t, p.created, p.deleted[1:])
}

func TestGitHubRunnerKeepsAMachineThatJustTookAnotherJob(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	p, _ := fakeGitHub{script: "sleep 1; echo done > " + quote(marker), jobOver: true, busyUntil: marker, stopAfter: 5 * time.Second}.serve(t)
	assert.FileExists(t, marker, "GitHub still said not busy, but refused to remove the runner: its job must finish")
	assert.Equal(t, p.created, p.deleted[1:])
}

func TestIdleRunnerCanTakeAnotherQueuedJob(t *testing.T) {
	old := githubPollDelay
	githubPollDelay = time.Millisecond
	defer func() { githubPollDelay = old }()

	for _, tc := range []struct {
		name, conclusion string
		next             githubJob
		polls            int
	}{
		{"cancelled after assignment", "cancelled", githubJob{ID: 11, Labels: []string{Label}}, 1},
		{"integration still queued", "success", githubJob{ID: 11, Labels: []string{Label}}, 2},
		{"another OS", "success", githubJob{ID: 11, Labels: []string{Label, "windows"}}, 1},
		{"other pool", "success", githubJob{ID: 11, Labels: []string{"ubuntu-latest"}}, 1},
		{"stale original job", "success", githubJob{ID: 10, Labels: []string{Label}}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var polls, lookups, deletes int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /repos/o/r/actions/jobs/10":
					lookups++
					_, _ = io.WriteString(w, `{"id":10,"runner_id":9,"status":"completed","conclusion":"`+tc.conclusion+`"}`)
				case "GET /repos/o/r/actions/runners/7":
					polls++
					_, _ = io.WriteString(w, `{"busy":false}`)
				case "DELETE /repos/o/r/actions/runners/7":
					deletes++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			d := jobDispatcher{runner: &GitHubRunner{Repo: "o/r", Kind: GCP, url: server.URL}}
			d.uncovered([]githubJob{tc.next}, nil)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			d.stopWhenIdle(ctx, cancel, githubJob{ID: 10, RunnerID: 7}, "/actions/runners/7")
			server.Close()
			assert.ErrorIs(t, ctx.Err(), context.Canceled)
			assert.Equal(t, tc.polls, polls)
			assert.Equal(t, 1, lookups, "the terminal result is already known")
			assert.Equal(t, 1, deletes)
		})
	}
}

func TestGitHubRunnerLimitsMachinesPerJob(t *testing.T) {
	p, registrations := fakeGitHub{script: "true", staysQueue: true, stopAfter: 3 * time.Second}.serve(t)
	assert.Equal(t, githubAttempts, registrations, "a job that stays queued must not start machines without end")
	assert.Equal(t, p.created, p.deleted[1:])
}
