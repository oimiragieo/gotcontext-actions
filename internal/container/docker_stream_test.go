//go:build !(WITHOUT_DOCKER || !(linux || darwin || windows || netbsd))

package container

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/iotest"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

func TestDockerStreamReadFailure(t *testing.T) {
	sentinel := errors.New("interrupted stream")
	stream := io.MultiReader(strings.NewReader("{\"status\":\"working\"}\n"), iotest.ErrReader(sentinel))
	require.ErrorIs(t, logDockerResponse(logrus.New(), io.NopCloser(stream), false), sentinel)
}

func TestDockerPullStreamFailure(t *testing.T) {
	for _, retry := range []bool{false, true} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/_ping") {
				w.Header().Set("API-Version", "1.52")
				return
			}
			if !strings.HasSuffix(r.URL.Path, "/images/create") {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			if calls.Add(1) == 1 && retry {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"message":"unauthorized"}`)
				return
			}
			_, _ = io.WriteString(w, `{"errorDetail":{"message":"layer unavailable"}}`+"\n")
		}))
		t.Cleanup(srv.Close)
		t.Setenv("DOCKER_HOST", "tcp://"+srv.Listener.Addr().String())
		t.Setenv("DOCKER_TLS_VERIFY", "")
		t.Setenv("DOCKER_CERT_PATH", "")
		t.Setenv("DOCKER_API_VERSION", "1.52")
		err := NewDockerPullExecutor(NewDockerPullExecutorInput{Image: "alpine:latest", ForcePull: true, Username: "fixture", Password: "fixture"})(t.Context())
		require.ErrorContains(t, err, "layer unavailable")
		if retry {
			require.EqualValues(t, 2, calls.Load())
		}
	}
}
