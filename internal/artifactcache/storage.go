package artifactcache

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Storage keeps cache blobs below rootDir. Every access goes through an
// os.Root, so a symlink placed in the cache directory cannot redirect a read
// or write outside it.
type Storage struct {
	rootDir string
}

func NewStorage(rootDir string) (*Storage, error) {
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, err
	}
	return &Storage{
		rootDir: rootDir,
	}, nil
}

func (s *Storage) open() (*os.Root, error) {
	if err := os.MkdirAll(s.rootDir, 0o755); err != nil {
		return nil, err
	}
	return os.OpenRoot(s.rootDir)
}

func (s *Storage) Exist(id uint64) (bool, error) {
	root, err := s.open()
	if err != nil {
		return false, err
	}
	defer root.Close()
	if _, err := root.Stat(s.filename(id)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return true, nil
}

// writeStage never truncates a previously accepted chunk on failed retry.
// Work in the reservation directory so garbage collection also covers crashes.
func (s *Storage) writeStage(root *os.Root, id uint64, name string, write func(*os.File) error) (err error) {
	dir := s.tempDir(id)
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".partial-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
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
	return root.Rename(tmp, name)
}

func (s *Storage) Write(id uint64, offset int64, reader io.Reader) error {
	return s.writeRange(id, offset, -1, reader)
}

var errRange = errors.New("invalid cache byte range")

func (s *Storage) writeRange(id uint64, offset, length int64, reader io.Reader) error {
	root, err := s.open()
	if err != nil {
		return err
	}
	defer root.Close()
	return s.writeStage(root, id, s.tempName(id, offset), func(f *os.File) error {
		if length >= 0 {
			reader = io.LimitReader(reader, length+1)
		}
		n, err := io.Copy(f, reader)
		if err == nil && length >= 0 && n != length {
			return errRange
		}
		return err
	})
}

// Commit publishes a contiguous blob but keeps the chunks available for retry
// until the handler confirms the corresponding database transaction.
func (s *Storage) Commit(id uint64, size int64) (int64, error) {
	root, err := s.open()
	if err != nil {
		return 0, err
	}
	defer root.Close()
	names, err := s.tempNames(root, id)
	if err != nil {
		return 0, err
	}
	if len(names) == 0 {
		return 0, errRange
	}
	name := s.filename(id)
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return 0, err
	}
	var written int64
	err = s.writeStage(root, id, name, func(out *os.File) error {
		for _, part := range names {
			start, err := strconv.ParseInt(filepath.Base(part), 16, 64)
			if err != nil || start != written {
				return errRange
			}
			f, err := root.Open(part)
			if err != nil {
				return err
			}
			n, err := io.Copy(out, f)
			if err = errors.Join(err, f.Close()); err != nil {
				return err
			}
			written += n
		}
		// Older actions/cache clients omit the total size.
		if size >= 0 && written != size {
			return fmt.Errorf("%w: %d bytes, expected %d", errRange, written, size)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return written, nil
}

func (s *Storage) discardChunks(id uint64) error {
	root, err := s.open()
	if err != nil {
		return err
	}
	defer root.Close()
	return root.RemoveAll(s.tempDir(id))
}

func (s *Storage) Serve(w http.ResponseWriter, r *http.Request, id uint64) {
	root, err := s.open()
	if err != nil {
		http.Error(w, "500 internal server error", http.StatusInternalServerError)
		return
	}
	defer root.Close()
	f, err := root.Open(s.filename(id))
	if err != nil {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		http.Error(w, "404 page not found", http.StatusNotFound)
		return
	}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (s *Storage) Remove(id uint64) error {
	root, err := s.open()
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.RemoveAll(s.tempDir(id)); err != nil {
		return err
	}
	err = root.Remove(s.filename(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Storage) filename(id uint64) string {
	return filepath.Join(fmt.Sprintf("%02x", id%0xff), fmt.Sprint(id))
}

func (s *Storage) tempDir(id uint64) string {
	return filepath.Join("tmp", fmt.Sprint(id))
}

func (s *Storage) tempName(id uint64, offset int64) string {
	return filepath.Join(s.tempDir(id), fmt.Sprintf("%016x", offset))
}

func (s *Storage) tempNames(root *os.Root, id uint64) ([]string, error) {
	dir := s.tempDir(id)
	files, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, v := range files {
		if v.Type().IsRegular() && !strings.HasPrefix(v.Name(), ".partial-") {
			names = append(names, filepath.Join(dir, v.Name()))
		}
	}
	return names, nil
}
