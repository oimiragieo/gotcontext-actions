package cloud

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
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

func TestIdleJobResult(t *testing.T) {
	parent, shutdown := context.WithCancel(t.Context())
	defer shutdown()
	run, idle := context.WithCancel(parent)
	idle()
	require.NoError(t, jobRunError(parent, run, context.Canceled))
	require.NoError(t, jobRunError(parent, run, errors.Join(context.Canceled, nil)))
	failed := errors.New("workflow failed")
	require.ErrorIs(t, jobRunError(parent, run, errors.Join(errors.Join(failed, context.Canceled))), failed)
	for _, failure := range []error{errors.New("creation failed"), errors.New("exit status 1"), errStillBilling, errDispatcherState} {
		require.ErrorIs(t, jobRunError(parent, run, failure), failure)
	}
	require.ErrorIs(t, jobRunError(parent, run, errors.Join(context.Canceled, errStillBilling)), errStillBilling)
	shutdown()
	require.ErrorIs(t, jobRunError(parent, run, context.Canceled), context.Canceled)
}

func TestServeReportsFailedTeardownOnCancel(t *testing.T) {
	old := teardownRetryDelay
	teardownRetryDelay = time.Millisecond
	t.Cleanup(func() { teardownRetryDelay = old })
	// The provider cancels on Create. A timer could fire before the queue is read.
	ctx, cancel := context.WithCancel(t.Context())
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
	var buf bytes.Buffer
	logger := logrus.New()
	logger.SetOutput(&buf)
	logger.SetLevel(logrus.DebugLevel)
	logger.SetFormatter(&logrus.JSONFormatter{})
	err := g.Serve(common.WithLogger(ctx, logger))
	require.ErrorIs(t, ctx.Err(), context.Canceled)
	require.NotEmpty(t, p.name)
	require.ErrorIs(t, err, errStillBilling)
	require.ErrorContains(t, err, p.name)
	state, err := g.openState()
	require.NoError(t, err)
	defer func() { require.NoError(t, state.close()) }()
	names, err := state.tracked()
	require.NoError(t, err)
	require.Contains(t, names, p.name)
	events := map[string]int{}
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var e map[string]any
		require.NoError(t, json.Unmarshal(line, &e))
		event, ok := e["event"].(string)
		if !ok {
			continue
		}
		events[event]++
		require.Equal(t, "o/r", e["repo"])
		require.Equal(t, GCP, e["provider"])
		switch event {
		case "cloud_machine_start", "cloud_machine_finish":
			require.Equal(t, p.name, e["machine"])
			require.Equal(t, float64(10), e["job_id"])
			require.Equal(t, float64(1), e["attempt"])
			if event == "cloud_machine_finish" {
				require.Equal(t, "teardown_failed", e["outcome"])
				require.Contains(t, e, "duration_ms")
			}
		case "cloud_queue":
			require.Equal(t, float64(1), e["queued"])
			require.Contains(t, e, "active")
		}
	}
	require.Equal(t, 1, events["cloud_machine_start"])
	require.Equal(t, 1, events["cloud_machine_finish"])
	require.Positive(t, events["cloud_queue"])
}

func TestServeRequiresWritableRecoveryState(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cancel()
	g := GitHubRunner{Repo: "o/r", Kind: GCP, StateFile: t.TempDir(), MaxMachines: 1, url: "http://127.0.0.1:1"}
	require.ErrorContains(t, g.Serve(ctx), "dispatcher state")
}

func TestDispatcherStateScopeAndLock(t *testing.T) {
	name := filepath.Join(t.TempDir(), "legacy")
	require.NoError(t, os.WriteFile(name, []byte("gca-old\n"), 0600))
	g := GitHubRunner{StateFile: name, Repo: "o/r", Kind: GCP, StateScope: "one"}
	s, err := g.openState()
	require.NoError(t, err)
	other, err := g.openState()
	if other != nil {
		_ = other.close()
	}
	require.Error(t, err)
	require.NoError(t, s.track("gca-new", true))
	require.NoError(t, s.close())
	g.StateScope = "two"
	s, err = g.openState()
	require.NoError(t, err)
	names, err := s.tracked()
	require.NoError(t, err)
	require.Empty(t, names)
	require.NoError(t, s.close())
	g.StateScope = "one"
	s, err = g.openState()
	require.NoError(t, err)
	defer func() { require.NoError(t, s.close()) }()
	names, err = s.tracked()
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"gca-old", "gca-new"}, names)
}
