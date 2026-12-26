package artifacts

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/julienschmidt/httprouter"
)

type brokenFS struct{}

func (brokenFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func TestDownloadStorageErrors(t *testing.T) {
	for _, tt := range []struct {
		name    string
		storage fs.FS
		want    int
	}{
		{"empty", fstest.MapFS{}, http.StatusNotFound},
		{"real-empty", readWriteFSImpl{base: t.TempDir()}, http.StatusNotFound},
		{"permission", brokenFS{}, http.StatusInternalServerError},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base := "artifacts"
			if real, ok := tt.storage.(readWriteFSImpl); ok {
				base = real.base
			}
			router := httprouter.New()
			downloads(router, base, tt.storage)
			for _, url := range []string{"/_apis/pipelines/workflows/1/artifacts", "/download/1?itemPath=missing", "/artifact/1/missing"} {
				rr := httptest.NewRecorder()
				router.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, url, nil))
				if rr.Code != tt.want {
					t.Errorf("%s: got %d, want %d", url, rr.Code, tt.want)
				}
			}
		})
	}
}
