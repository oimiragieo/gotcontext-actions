package cloud

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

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
