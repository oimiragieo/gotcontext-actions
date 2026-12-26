package cloud

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type interruptedProvider struct {
	cancel    context.CancelFunc
	name      string
	deleteErr error
}

func (p *interruptedProvider) Create(_ context.Context, m Machine) (Endpoint, error) {
	p.name = m.Name
	p.cancel()
	return Endpoint{}, context.Canceled
}

func (p *interruptedProvider) Delete(_ context.Context, _ string) error {
	return p.deleteErr
}

func TestServeReportsFailedTeardownOnCancel(t *testing.T) {
	old := teardownRetryDelay
	teardownRetryDelay = time.Millisecond
	t.Cleanup(func() { teardownRetryDelay = old })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := &interruptedProvider{cancel: cancel, deleteErr: errors.New("provider unavailable")}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r/actions/runs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1,"head_repository":{"full_name":"o/r"}}]}`))
	})
	mux.HandleFunc("GET /repos/o/r/actions/runs/1/jobs", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"jobs":[{"id":10,"status":"queued","labels":["gotcontext-actions"]}]}`))
	})
	mux.HandleFunc("POST /repos/o/r/actions/runners/generate-jitconfig", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"runner":{"id":7},"encoded_jit_config":"test"}`))
	})
	s := httptest.NewServer(mux)
	defer s.Close()
	g := GitHubRunner{Repo: "o/r", Kind: GCP, MaxMachines: 1, NewProvider: func() Provider { return p },
		Machine: Machine{MaxDuration: time.Minute}, url: s.URL, StateFile: filepath.Join(t.TempDir(), "machines")}
	err := g.Serve(ctx)
	require.NotEmpty(t, p.name)
	require.ErrorIs(t, err, errStillBilling)
	require.ErrorContains(t, err, p.name)
	data, readErr := os.ReadFile(g.StateFile)
	require.NoError(t, readErr)
	require.Contains(t, string(data), p.name)
}
