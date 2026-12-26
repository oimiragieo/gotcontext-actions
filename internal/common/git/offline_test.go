package git

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOfflineCloneDoesNotContactRemote(t *testing.T) {
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.NotFound(w, r) }))
	defer s.Close()
	err := NewGitCloneExecutor(NewGitCloneExecutorInput{URL: s.URL, Dir: t.TempDir(), Ref: "main", OfflineMode: true})(t.Context())
	require.Error(t, err)
	require.Zero(t, requests.Load())
}
