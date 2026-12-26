package artifacts

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestBlockListOrderAndRetry(t *testing.T) {
	srv, base, key := newTestServer(t)
	token, err := common.CreateSignedAuthorizationToken(key, 7, 7, 7)
	require.NoError(t, err)
	post := func(method, body string, code int) string {
		t.Helper()
		status, data := doRequest(t, "POST", srv.URL+ArtifactV4RouteBase+"/"+method, token, body)
		require.Equal(t, code, status, data)
		return data
	}
	created := CreateArtifactResponse{}
	require.NoError(t, protojson.Unmarshal([]byte(post("CreateArtifact", `{"workflowRunBackendId":"7","workflowJobRunBackendId":"7","name":"art","version":4}`, 200)), &created))
	put := func(comp, body string, code int) {
		t.Helper()
		status, data := doRequest(t, "PUT", created.SignedUploadUrl+"&comp="+comp, "", body)
		require.Equal(t, code, status, data)
	}
	const list = `<?xml version="1.0" encoding="utf-8"?><BlockList><Latest>YQ==</Latest><Latest>Yg==</Latest></BlockList>`
	const finalize = `{"workflowRunBackendId":"7","workflowJobRunBackendId":"7","name":"art","size":"4"}`
	put("block&blockid=Yg%3D%3D", "xx", 201)
	put("blocklist", list, 400)
	put("block&blockid=YQ%3D%3D", "ab", 201)
	post("FinalizeArtifact", finalize, 400)
	put("blocklist", list, 201)
	put("block&blockid=Yg%3D%3D", "cd", 201)
	post("FinalizeArtifact", finalize, 400)
	put("blocklist", list, 201)
	put("blocklist", list, 201)
	// The response to a successful PUT may be lost, causing a late replay.
	put("block&blockid=YQ%3D%3D", "ab", 201)
	post("FinalizeArtifact", finalize, 200)
	data, err := os.ReadFile(filepath.Join(base, "7", "art", "art.zip"))
	require.NoError(t, err)
	require.Equal(t, "abcd", string(data))
	signed := GetSignedArtifactURLResponse{}
	require.NoError(t, protojson.Unmarshal([]byte(post("GetSignedArtifactURL", `{"workflowRunBackendId":"7","workflowJobRunBackendId":"7","name":"art"}`, 200)), &signed))
	status, payload := doRequest(t, "GET", signed.SignedUrl, "", "")
	require.Equal(t, 200, status)
	require.Equal(t, "abcd", payload)
}
