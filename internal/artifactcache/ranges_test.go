package artifactcache

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

func TestDiscontinuousChunks(t *testing.T) {
	for _, offset := range []int64{1, 3} {
		s, err := NewStorage(t.TempDir())
		require.NoError(t, err)
		require.NoError(t, s.Write(1, offset, strings.NewReader("cd")))
		require.NoError(t, s.Write(1, 0, strings.NewReader("ab")))
		_, err = s.Commit(1, 4)
		require.Error(t, err, "gap or overlap at %d", offset)
		ok, err := s.Exist(1)
		require.NoError(t, err)
		require.False(t, ok)
	}
}
func TestCommitRetry(t *testing.T) {
	s, err := NewStorage(t.TempDir())
	require.NoError(t, err)
	require.NoError(t, s.Write(1, 0, strings.NewReader("ab")))
	_, err = s.Commit(1, 4)
	require.Error(t, err)
	require.NoError(t, s.Write(1, 2, strings.NewReader("cd")))
	require.Error(t, s.Write(1, 2, io.MultiReader(strings.NewReader("x"), iotest.ErrReader(errors.New("broken")))))
	n, err := s.Commit(1, 4)
	require.NoError(t, err)
	require.EqualValues(t, 4, n)
	rr := httptest.NewRecorder()
	s.Serve(rr, httptest.NewRequest(http.MethodGet, "/", nil), 1)
	require.Equal(t, "abcd", rr.Body.String())
}
