package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type capacityFailure struct{ attempts atomic.Int32 }

func (p *capacityFailure) Create(_ context.Context, _ Machine) (Endpoint, error) {
	p.attempts.Add(1)
	return Endpoint{}, errors.New("no capacity")
}
func (p *capacityFailure) Delete(context.Context, string) error { return nil }

func TestRegistrationFailuresDoNotSpendMachineBudget(t *testing.T) {
	old := githubPollDelay
	githubPollDelay = time.Millisecond
	t.Cleanup(func() { githubPollDelay = old })
	state := filepath.Join(t.TempDir(), "runner")
	p := &capacityFailure{}
	for round := range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		var attempts atomic.Int32
		var polls atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, r *http.Request) {
			// Observe several more polls after exhausting the budget. Counting
			// polls during startup races against machine creation on slow hosts.
			if round == 1 && p.attempts.Load() >= githubAttempts && r.URL.Query().Get("status") == "queued" && polls.Add(1) > 3 {
				cancel()
			}
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1,"head_repository":{"full_name":"o/r"}}]}`))
		})
		mux.HandleFunc("GET /repos/o/r/actions/runs/1/jobs", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"jobs":[{"id":10,"status":"queued","labels":["gotcontext-actions"]}]}`))
		})
		mux.HandleFunc("POST /repos/o/r/actions/runners/generate-jitconfig", func(w http.ResponseWriter, _ *http.Request) {
			if attempts.Add(1) <= 3 && round == 0 {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`{"runner":{"id":7},"encoded_jit_config":"test"}`))
		})
		mux.HandleFunc("DELETE /repos/o/r/actions/runners/7", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
			if round == 0 && p.attempts.Load() >= 1 {
				cancel()
			}
		})
		s := httptest.NewServer(mux)
		g := GitHubRunner{Repo: "o/r", Kind: GCP, StateFile: state, NewProvider: func() Provider { return p }, MaxMachines: 1, Machine: Machine{MaxDuration: time.Minute}, url: s.URL}
		err := g.Serve(ctx)
		cause := ctx.Err()
		cancel()
		s.Close()
		require.NoError(t, err)
		require.ErrorIs(t, cause, context.Canceled)
		if round == 0 {
			require.Equal(t, int32(1), p.attempts.Load())
			require.Equal(t, int32(4), attempts.Load())
		} else {
			require.Equal(t, int32(githubAttempts), p.attempts.Load())
			require.Equal(t, int32(2), attempts.Load())
		}
	}
}

// A short gate stays queued when its one-job runner picks up a longer test.
// Poll past the assignment while the original machine is still in use.
func TestRunnerTookAnotherJob(t *testing.T) {
	old := githubPollDelay
	githubPollDelay = time.Millisecond
	t.Cleanup(func() { githubPollDelay = old })

	for _, tc := range []struct{ limit, assigned, want int }{
		{4, 7, 2}, // our runner took the test
		{2, 9, 1}, // someone else's runner took it
		{1, 7, 1}, // the busy machine still counts against the limit
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var started, polls, registrations atomic.Int32
		mux := http.NewServeMux()
		mux.HandleFunc("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1,"head_repository":{"full_name":"o/r"}}]}`))
		})
		mux.HandleFunc("GET /repos/o/r/actions/runs/1/jobs", func(w http.ResponseWriter, _ *http.Request) {
			if started.Load() == 0 {
				_, _ = w.Write([]byte(`{"jobs":[{"id":10,"name":"api-gate","status":"queued","labels":["gotcontext-actions"]}]}`))
				return
			}
			if polls.Add(1) > 8 {
				cancel()
			}
			_, _ = fmt.Fprintf(w, `{"jobs":[{"id":10,"name":"api-gate","status":"queued","labels":["gotcontext-actions"]},
				{"id":11,"name":"test","status":"in_progress","runner_id":%d}]}`, tc.assigned)
		})
		mux.HandleFunc("POST /repos/o/r/actions/runners/generate-jitconfig", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, `{"runner":{"id":%d},"encoded_jit_config":"test"}`, 6+registrations.Add(1))
		})
		s := httptest.NewServer(mux)
		g := GitHubRunner{Repo: "o/r", Kind: GCP, MaxMachines: tc.limit, url: s.URL,
			StateFile: filepath.Join(t.TempDir(), "machines"), Machine: Machine{MaxDuration: time.Minute},
			NewProvider: func() Provider {
				return &interruptedProvider{cancel: func() {
					started.Add(1)
					<-ctx.Done()
				}}
			},
		}
		err := g.Serve(ctx)
		cause := ctx.Err()
		cancel()
		s.Close()
		require.NoError(t, err)
		require.ErrorIs(t, cause, context.Canceled)
		require.EqualValues(t, tc.want, registrations.Load(), "limit %d, runner %d", tc.limit, tc.assigned)
		require.Equal(t, registrations.Load(), started.Load())
	}
}

func TestQueueCapacity(t *testing.T) {
	g := &GitHubRunner{Kind: GCP}
	gate := githubJob{ID: 10, Labels: []string{Label, "linux"}}
	test := githubJob{ID: 11, Labels: []string{Label}}
	gate.RunnerID, test.RunnerID = 7, 8
	d := jobDispatcher{runner: g, running: map[*githubJob]int64{&gate: 0, &test: 0}}

	// A missing run page does not say the machine for job 11 is idle.
	next := githubJob{ID: 12, Labels: []string{Label}}
	require.Equal(t, []githubJob{next}, d.uncovered([]githubJob{next}, nil))
	require.Equal(t, []githubJob{next}, d.uncovered([]githubJob{next}, map[int64]int64{11: 0}))
	assert.Equal(t, []githubJob{next}, d.uncovered([]githubJob{next}, map[int64]int64{11: 9}))

	// Runner 7 took job 12 and a separate runner picked up job 11.
	other := jobDispatcher{runner: g, running: map[*githubJob]int64{&gate: 0, &test: 0}}
	require.Empty(t, other.uncovered([]githubJob{gate}, map[int64]int64{12: 7, 11: 9}))

	// Runner 7 took job 11. Runner 8 can cover the gate exactly once.
	assigned := map[int64]int64{11: 7}
	require.Equal(t, []githubJob{next}, d.uncovered([]githubJob{gate, next}, assigned))
	require.Equal(t, []githubJob{next}, d.uncovered([]githubJob{next, gate}, assigned))
	test.Labels = []string{Label, "windows"}
	require.Equal(t, []githubJob{gate}, d.uncovered([]githubJob{gate}, assigned))
	gate.Labels = []string{Label}
	require.Empty(t, d.uncovered([]githubJob{gate}, assigned), "the gate can also use a Windows spare")
	test.Labels = []string{Label}
	g.MaxMachines = 4
	d.machines = map[int64]int{10: githubAttempts}
	require.Zero(t, d.admit(t.Context(), &gate), "a displaced job keeps its attempt limit")
	assert.Equal(t, []githubJob{next}, d.uncovered([]githubJob{next, gate}, assigned))
	assert.Empty(t, d.uncovered([]githubJob{gate}, nil), "a partial page cannot erase the assignment")
	delete(d.running, &test) // only the machine that actually took job 11 remains
	require.Equal(t, []githubJob{gate}, d.uncovered([]githubJob{gate}, nil), "a consumed runner cannot become available during teardown")
	require.Empty(t, d.uncovered([]githubJob{test}, nil), "a stale poll cannot duplicate a job that is already running")
}
