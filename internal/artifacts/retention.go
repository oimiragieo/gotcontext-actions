package artifacts

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Explicit V4 deadlines survive server restarts. Unmarked archives retain
// their original lifetime. Expiration runs on access, not a background timer.
type retention struct {
	Deadline  time.Time
	Published time.Time
	Size      int64
}

func marker(dir string) string { return filepath.Join(".retention", dir) }

func forgetDeadline(root *os.Root, dir string) error {
	if err := root.Remove(marker(dir)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func saveDeadline(root *os.Root, dir string, r retention) error {
	path := marker(dir)
	if err := root.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeUpload(root, path, bytes.NewReader(data))
}

func loadDeadline(root *os.Root, dir string) (retention, error) {
	var r retention
	data, err := root.ReadFile(marker(dir))
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(data, &r)
	return r, err
}

func recordPublication(root *os.Root, stage, dir string) error {
	r, err := loadDeadline(root, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !r.Deadline.After(time.Now()) {
		return fs.ErrInvalid
	}
	info, err := root.Stat(stage)
	if err != nil {
		return err
	}
	r.Published = info.ModTime()
	r.Size = info.Size()
	return saveDeadline(root, dir, r)
}

var expiryLocks [64]sync.Mutex

func expireOnRead(root *os.Root, path string) error {
	parts := strings.Split(filepath.ToSlash(path), "/")
	if len(parts) < 2 {
		return nil
	}
	dir := filepath.Join(parts[0], parts[1])
	lock := &expiryLocks[artifactNameToID(strings.ToLower(dir))%int64(len(expiryLocks))]
	lock.Lock()
	defer lock.Unlock()
	r, err := loadDeadline(root, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.Published.IsZero() || r.Deadline.After(time.Now()) {
		return nil
	}
	archive := filepath.Join(dir, parts[1]+".zip")
	info, err := root.Stat(archive)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Never recursively remove a directory during expiration. Legacy files can
	// share a directory with a managed ZIP, or replace it after publication.
	if !info.ModTime().Equal(r.Published) || info.Size() != r.Size || !info.Mode().IsRegular() {
		return nil
	}
	if err := root.Remove(archive); err != nil {
		return err
	}
	if err := forgetDeadline(root, dir); err != nil {
		return err
	}
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		if err := root.Remove(dir); err != nil {
			return err
		}
		return fs.ErrNotExist
	}
	return nil
}
