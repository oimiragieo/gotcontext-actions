package cloud

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestGitHubQueueFollowsRunAndJobPages(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case q.Get("status") == "in_progress":
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		case q.Get("status") == "queued" && q.Get("page") == "":
			w.Header().Set("Link", `<http://`+r.Host+r.URL.Path+`?status=queued&per_page=100&page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"workflow_runs":[]}`))
		case q.Get("status") == "queued" && q.Get("page") == "2":
			_, _ = w.Write([]byte(`{"workflow_runs":[{"id":1,"head_repository":{"full_name":"o/r"}}]}`))
		case r.URL.Path == "/repos/o/r/actions/runs/1/jobs" && q.Get("page") == "":
			w.Header().Set("Link", `<http://`+r.Host+r.URL.Path+`?per_page=100&page=2>; rel="next"`)
			_, _ = w.Write([]byte(`{"jobs":[{"id":10,"status":"queued"},{"id":12,"status":"queued"},{"id":13,"status":"queued"}]}`))
		case r.URL.Path == "/repos/o/r/actions/runs/1/jobs" && q.Get("page") == "2":
			_, _ = w.Write([]byte(`{"jobs":[{"id":10,"status":"queued"},{"id":11,"status":"queued"},
 {"id":12,"status":"in_progress","runner_id":7},{"id":13,"status":"in_progress"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer s.Close()
	g := GitHubRunner{Repo: "o/r", url: s.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	jobs, _, err := g.queuedJobs(ctx)
	require.NoError(t, err)
	require.Len(t, jobs, 2)
	require.Equal(t, int64(11), jobs[1].ID)
}

func TestRunPodDeleteConfirmsEveryPage(t *testing.T) {
	old := runpodPollDelay
	runpodPollDelay = time.Millisecond
	t.Cleanup(func() { runpodPollDelay = old })
	for _, test := range []string{"success", "cycle", "partial"} {
		t.Run(test, func(t *testing.T) {
			deleted := false
			pages := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == "DELETE" && r.URL.Path == "/pods/2":
					deleted = true
					w.WriteHeader(http.StatusNoContent)
				case r.URL.Query().Get("cursor") == "" || test == "cycle":
					_, _ = w.Write([]byte(`{"pods":[],"pagination":{"nextCursor":"a+b/z="}}`))
				case test == "partial":
					http.Error(w, "page unavailable", http.StatusBadRequest)
				case r.URL.Query().Get("cursor") == "a+b/z=":
					pages++
					if !deleted {
						_, _ = w.Write([]byte(`{"pods":[{"id":"2","name":"mine","status":"RUNNING"}]}`))
						return
					}
					_, _ = w.Write([]byte(`{"pods":[]}`))
				default:
					http.NotFound(w, r)
				}
			}))
			p := RunPodProvider{url: s.URL}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err := p.Delete(ctx, "mine")
			s.Close()
			if test != "success" {
				require.Error(t, err)
				require.NoError(t, ctx.Err())
				return
			}
			require.NoError(t, err)
			require.True(t, deleted)
			require.Equal(t, 2, pages)
		})
	}
}
