package artifacts

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// The upload directory stays outside the run until every check succeeds.
// Keep the published layout unchanged for archives from previous releases.
func (r *artifactV4Routes) withUpload(ctx *ArtifactContext, path string, op func(*os.Root, string, string) error) bool {
	disk, ok := r.fs.(diskStorage)
	if !ok {
		ctx.Error(http.StatusNotImplemented)
		return false
	}
	dest, err := disk.rel(path)
	if err != nil {
		storageError(ctx.Resp, err)
		return false
	}
	lock := &r.writes[artifactNameToID(strings.ToLower(dest))%int64(len(r.writes))]
	lock.Lock()
	defer lock.Unlock()
	root, err := disk.open()
	if err != nil {
		storageError(ctx.Resp, err)
		return false
	}
	defer root.Close()
	err = op(root, filepath.Join(".pending", dest), dest)
	switch {
	case err == nil:
		return true
	case errors.Is(err, fs.ErrExist):
		ctx.Error(http.StatusConflict)
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, fs.ErrInvalid):
		ctx.Error(http.StatusBadRequest)
	default:
		storageError(ctx.Resp, err)
	}
	return false
}

func writeUpload(root *os.Root, path string, body io.Reader) error {
	return stageFile(root, path, func(f *os.File) error { _, err := io.Copy(f, body); return err })
}

func stageFile(root *os.Root, path string, write func(*os.File) error) (err error) {
	tmp := filepath.Join(filepath.Dir(path), ".upload-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		// Successful rename consumes the staging path. Only roll back failed writes.
		if err != nil {
			if removeErr := root.Remove(tmp); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				err = errors.Join(err, fmt.Errorf("remove staged file: %w", removeErr))
			}
		}
	}()
	err = write(f)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return root.Rename(tmp, path)
}

func verifyUpload(root *os.Root, path string, req *FinalizeArtifactRequest) error {
	f, err := root.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != req.Size {
		return fs.ErrInvalid
	}
	if req.Hash != nil {
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		if !strings.EqualFold(req.Hash.Value, fmt.Sprintf("sha256:%x", h.Sum(nil))) {
			return fs.ErrInvalid
		}
	}
	return nil
}

// matchesUpload checks for an identical retry without buffering an entire
// block in memory. A wildcard legacy range may already have a suffix.
func matchesUpload(previous, staged *os.File, prefix bool) (bool, error) {
	old, err := previous.Stat()
	if err != nil {
		return false, err
	}
	current, err := staged.Stat()
	if err != nil {
		return false, err
	}
	n := current.Size()
	if old.Size() < n || (!prefix && old.Size() != n) {
		return false, nil
	}
	a, b := sha256.New(), sha256.New()
	if _, err := io.CopyN(a, previous, n); err != nil {
		return false, err
	}
	if _, err := io.CopyN(b, io.NewSectionReader(staged, 0, n), n); err != nil {
		return false, err
	}
	return bytes.Equal(a.Sum(nil), b.Sum(nil)), nil
}
