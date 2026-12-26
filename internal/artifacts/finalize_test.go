package artifacts

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestFinalizeVerifiedArtifact(t *testing.T) {
	srv, base, key := newTestServer(t)
	token, err := common.CreateSignedAuthorizationToken(key, 7, 7, 7)
	require.NoError(t, err)
	post := func(method, extra string, code int) string {
		t.Helper()
		status, body := doRequest(t, "POST", srv.URL+ArtifactV4RouteBase+"/"+method, token, `{"workflowRunBackendId":"7","workflowJobRunBackendId":"7"`+extra+"}")
		require.Equal(t, code, status, body)
		return body
	}
	created := CreateArtifactResponse{}
	const art = `,"name":"art"`
	require.NoError(t, protojson.Unmarshal([]byte(post("CreateArtifact", art+`,"version":4`, 200)), &created))
	dest := filepath.Join(base, "7", "art", "art.zip")
	require.NoFileExists(t, dest)
	post("FinalizeArtifact", art, 400)
	status, body := doRequest(t, "PUT", created.SignedUploadUrl+"&comp=block", "", "abc")
	require.Equal(t, 201, status, body)
	post("FinalizeArtifact", art+`,"size":"1"`, 400)
	post("FinalizeArtifact", art+`,"size":"3","hash":"sha256:wrong"`, 400)
	require.NoFileExists(t, dest)
	list := func() []*ListArtifactsResponse_MonolithArtifact {
		result := ListArtifactsResponse{}
		require.NoError(t, protojson.Unmarshal([]byte(post("ListArtifacts", "", 200)), &result))
		return result.Artifacts
	}
	require.Empty(t, list())
	post("FinalizeArtifact", art+fmt.Sprintf(`,"size":"3","hash":"sha256:%x"`, sha256.Sum256([]byte("abc"))), 200)
	items := list()
	require.Len(t, items, 1)
	require.EqualValues(t, 3, items[0].Size)
	post("CreateArtifact", art+`,"version":4`, 409)
	data, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "abc", string(data))
}
