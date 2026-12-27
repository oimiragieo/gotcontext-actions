package artifacts

import (
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

type failedRemoval struct{ WriteFS }

func (failedRemoval) RemoveAll(string) error { return fs.ErrPermission }

func TestDeleteFailure(t *testing.T) {
	r := artifactV4Routes{fs: failedRemoval{}, baseDir: t.TempDir()}
	w := httptest.NewRecorder()
	r.deleteArtifact(&ArtifactContext{Req: httptest.NewRequest("POST", "/", strings.NewReader(`{"workflowRunBackendId":"7","name":"art"}`)), Resp: w})
	require.Equal(t, 500, w.Code)
}

func TestExpiryAcrossRestart(t *testing.T) {
	srv, base, key := newTestServer(t)
	token, err := common.CreateSignedAuthorizationToken(key, 7, 7, 7)
	require.NoError(t, err)
	post := func(method, extra string, code int) string {
		t.Helper()
		status, body := doRequest(t, "POST", srv.URL+ArtifactV4RouteBase+"/"+method, token, `{"workflowRunBackendId":"7","workflowJobRunBackendId":"7"`+extra+"}")
		require.Equal(t, code, status, body)
		return body
	}
	const art = `,"name":"art"`
	created := CreateArtifactResponse{}
	post("CreateArtifact", art+`,"expiresAt":"2000-01-01T00:00:00Z"`, 400)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	require.NoError(t, protojson.Unmarshal([]byte(post("CreateArtifact", art+`,"expiresAt":"`+future+`"`, 200)), &created))
	status, body := doRequest(t, "PUT", created.SignedUploadUrl+"&comp=block", "", "abc")
	require.Equal(t, 201, status, body)
	post("FinalizeArtifact", art+`,"size":"3"`, 200)
	path := filepath.Join(base, "7", "art", "art.zip")
	require.FileExists(t, path)
	srv.Close()
	old := filepath.Join(base, "7", "old", "old.zip")
	require.NoError(t, os.MkdirAll(filepath.Dir(old), 0o755))
	require.NoError(t, os.WriteFile(old, []byte("old"), 0o600))
	srv = httptest.NewServer(newHandler(base, key))
	defer srv.Close()
	require.Contains(t, post("ListArtifacts", "", 200), `"art"`)
	// Advance the persisted deadline without depending on sleeps or host clock changes.
	marker := filepath.Join(base, ".retention", "7", "art")
	data, err := os.ReadFile(marker)
	require.NoError(t, err)
	require.Contains(t, string(data), future)
	require.NoError(t, os.WriteFile(marker, []byte(strings.Replace(string(data), future, "2000-01-01T00:00:00Z", 1)), 0o600)) //nolint:gosec // G703: marker is under this test's own temp dir
	code, _ := doRequest(t, "GET", srv.URL+"/artifact/7/art/art.zip", token, "")
	require.Equal(t, 404, code)
	require.NoFileExists(t, path)
	require.FileExists(t, old)
	require.Contains(t, post("ListArtifacts", "", 200), "old")
}
