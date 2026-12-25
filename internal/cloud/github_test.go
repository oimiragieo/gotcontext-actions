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

func TestGitHubRunnerWants(t *testing.T) {
	g := &GitHubRunner{Kind: GCP}
	assert.True(t, g.wants([]string{"self-hosted", "gotcontext-actions"}))
	assert.True(t, g.wants([]string{"Self-Hosted", "Linux", "X64", "gotcontext-actions", "gcp"}))
	assert.False(t, g.wants([]string{"ubuntu-latest"}))
	assert.False(t, g.wants([]string{"self-hosted"}), "other self-hosted runners' jobs are not ours")
	assert.False(t, g.wants([]string{"self-hosted", "gotcontext-actions", "runpod"}))
	assert.False(t, g.wants([]string{"self-hosted", "gotcontext-actions", "gpu"}))
}

// serveFakeGitHub runs Serve against a fake GitHub with one job for this tool
// and one for GitHub's own runners, until the job's runner is deleted.
func serveFakeGitHub(t *testing.T, script string, jobOver bool) (p *fakeProvider, registrations int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake machine needs a POSIX shell")
	}
	dialRetryDelay, teardownRetryDelay, githubPollDelay = 10*time.Millisecond, 10*time.Millisecond, 20*time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	status := "queued"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
		switch r.Method + " " + r.URL.Path {
		case "GET /repos/o/r/actions/runs":
			if r.URL.Query().Get("status") == "queued" {
				_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1}]}`))
				return
			}
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		case "GET /repos/o/r/actions/runs/1/jobs":
			_, _ = w.Write([]byte(`{"jobs":[
				{"id":10,"name":"ours","status":"` + status + `","labels":["self-hosted","gotcontext-actions"]},
				{"id":11,"name":"hosted","status":"queued","labels":["ubuntu-latest"]}]}`))
		case "POST /repos/o/r/actions/runners/generate-jitconfig":
			registrations++
			if jobOver {
				status = "completed"
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"runner":{"id":7},"encoded_jit_config":"jit-secret"}`))
		case "GET /repos/o/r/actions/jobs/10":
			_, _ = w.Write([]byte(`{"id":10,"status":"` + status + `"}`))
		case "GET /repos/o/r/actions/runners/7":
			_, _ = w.Write([]byte(`{"id":7,"busy":false}`))
		case "DELETE /repos/o/r/actions/runners/7":
			status = "completed"
			w.WriteHeader(http.StatusNoContent)
			cancel()
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	defer server.Close()

	p = &fakeProvider{t: t, root: filepath.Join(t.TempDir(), "root")}
	g := &GitHubRunner{
		Repo: "o/r", Token: "token", Kind: GCP, MaxMachines: 1,
		NewProvider: func() Provider { return p },
		Machine:     Machine{MaxDuration: time.Minute},
		Stdout:      io.Discard, Stderr: io.Discard,
		url: server.URL, script: script,
	}
	require.NoError(t, g.Serve(ctx))
	return p, registrations
}

func TestGitHubRunnerRunsAQueuedJob(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	p, registrations := serveFakeGitHub(t, "cat jitconfig > "+quote(marker), false)
	config, err := os.ReadFile(marker)
	require.NoError(t, err)
	assert.Equal(t, "jit-secret", string(config))
	assert.Equal(t, 1, registrations, "the job for GitHub's own runners gets no machine")
	assert.Len(t, p.created, 1)
	assert.Equal(t, p.created, p.deleted)
}

func TestGitHubRunnerStopsAnIdleMachine(t *testing.T) {
	start := time.Now()
	p, _ := serveFakeGitHub(t, "exec sleep 60", true)
	assert.Less(t, time.Since(start), 30*time.Second, "a machine whose job was cancelled must not wait for its limit")
	assert.Len(t, p.created, 1)
	assert.Equal(t, p.created, p.deleted)
}
