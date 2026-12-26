package artifacts

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
)

func TestV3ChunkRetries(t *testing.T) {
	srv, base, key := newTestServer(t)
	token, err := common.CreateSignedAuthorizationToken(key, 7, 7, 7)
	require.NoError(t, err)
	path := filepath.Join(base, "7", "art", "file.txt")
	endpoint := srv.URL + "/_apis/pipelines/workflows/7/artifacts"
	status, body := doRequest(t, "POST", endpoint, token, `{"type":"actions_storage","name":"art"}`)
	require.Equal(t, 200, status)
	var created FileContainerResourceURL
	require.NoError(t, json.Unmarshal([]byte(body), &created))
	require.Equal(t, srv.URL+"/upload/7", created.FileContainerResourceURL)
	upload := func(header, body string, expected int) {
		t.Helper()
		req, err := http.NewRequest("PUT", created.FileContainerResourceURL+"?itemPath=art/file.txt", strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Range", header)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, expected, resp.StatusCode)
	}
	t.Run("unknown total", func(t *testing.T) {
		upload("bytes 0-1/*", "ab", 200)
		upload("bytes 2-3/*", "cd", 200)
		upload("bytes 0-1/*", "ab", 200)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "abcd", string(data))
		code, _ := doRequest(t, "PATCH", endpoint+"?artifactName=art", token, `{"Size":4}`)
		require.Equal(t, 200, code)
		code, payload := doRequest(t, "GET", srv.URL+"/artifact/7/art/file.txt", token, "")
		require.Equal(t, 200, code)
		require.Equal(t, "abcd", payload)
		upload("bytes 0-1/*", "XY", 200)
		data, err = os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, "XY", string(data))
	})
	require.NoError(t, os.Remove(path))
	upload("bytes 2-3/4", "cd", 200)
	require.NoFileExists(t, path)
	upload("bytes 1-2/4", "bc", 400)
	upload("bytes 2-3/4", "Z", 400)
	upload("bytes 2-3/4", "cd", 200)
	upload("bytes 0-1/4", "ab", 200)
	upload("bytes 2-3/4", "cd", 200)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "abcd", string(data))
}
