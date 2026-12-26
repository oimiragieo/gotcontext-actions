package artifactcache

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/julienschmidt/httprouter"
	"github.com/stretchr/testify/require"
)

func TestCachePublishAfterRestart(t *testing.T) {
	dir := t.TempDir()
	h, err := StartHandler(dir, "", "127.0.0.1", 0, nil)
	require.NoError(t, err)
	defer func() {
		if h != nil {
			h.Close()
		}
	}()
	request := func(method, path, body, header string, status int) string {
		t.Helper()
		req, err := http.NewRequest(method, h.ExternalURL()+apiPath+path, strings.NewReader(body))
		require.NoError(t, err)
		if header != "" {
			req.Header.Set("Content-Range", header)
		}
		res, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, status, res.StatusCode, string(data))
		return string(data)
	}
	var result struct{ CacheID uint64 }
	require.NoError(t, json.Unmarshal([]byte(request("POST", "/caches", "{}", "", 200)), &result))
	id := result.CacheID
	path := fmt.Sprintf("/caches/%d", id)
	blob := fmt.Sprintf("/artifacts/%d", id)
	request("PATCH", path, "cd", "bytes 2-3/*", 200)
	request("PATCH", path, "ab", "bytes 0-1/*", 200)
	request("PATCH", path, "Z", "bytes 0-1/*", 400)
	request("PATCH", path, "Zoo", "bytes 0-1/*", 400)
	// Simulate process exit between the durable rename and DB update.
	_, err = h.storage.Commit(id, 4)
	require.NoError(t, err)
	h.Close()
	h, err = StartHandler(dir, "", "127.0.0.1", 0, nil)
	require.NoError(t, err)

	request("GET", blob, "", "", 404)
	request("POST", path, "{\"size\":5}", "", 400)
	request("POST", path, "{\"size\":4}", "", 200)
	require.Equal(t, "abcd", request("GET", blob, "", "", 200))
}

type reservationExpiry func()

func (expire reservationExpiry) Read([]byte) (int, error) {
	expire()
	return 0, io.EOF
}

func TestUploadLosesReservation(t *testing.T) {
	h, err := StartHandler(t.TempDir(), "", "127.0.0.1", 0, nil)
	require.NoError(t, err)
	defer h.Close()
	cache := &Cache{Size: 2}
	db, err := h.openDB()
	require.NoError(t, err)
	require.NoError(t, insertCache(db, cache))
	require.NoError(t, db.Close())
	// Expire the reservation after validation, while the server consumes the body.
	expire := reservationExpiry(func() {
		db, err := h.openDB()
		require.NoError(t, err)
		require.NoError(t, db.Delete(cache.ID, cache))
		require.NoError(t, db.Close())
	})
	req := httptest.NewRequest("PATCH", "/", io.MultiReader(strings.NewReader("ab"), expire))
	req.Header.Set("Content-Range", "bytes 0-1/*")
	rec := httptest.NewRecorder()
	h.upload(rec, req, httprouter.Params{{Key: "id", Value: strconv.FormatUint(cache.ID, 10)}})
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
