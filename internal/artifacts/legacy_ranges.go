package artifacts

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

type diskStorage interface {
	open() (*os.Root, error)
	rel(string) (string, error)
}

var legacyRange = regexp.MustCompile(`^bytes ([0-9]+)-([0-9]+)/([0-9]+|\*)$`)

func writeLegacy(disk diskStorage, path, header string, body io.Reader) error {
	dest, err := disk.rel(path)
	if err != nil {
		return err
	}
	root, err := disk.open()
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join(".ranges", fmt.Sprintf("%x", sha256.Sum256([]byte(dest))))
	if header == "" {
		if err := root.RemoveAll(dir); err != nil {
			return err
		}
		if err := root.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return writeUpload(root, dest, body)
	}
	m := legacyRange.FindStringSubmatch(header)
	if m == nil {
		return fs.ErrInvalid
	}
	start, e1 := strconv.ParseInt(m[1], 10, 63)
	end, e2 := strconv.ParseInt(m[2], 10, 63)
	total, e3 := strconv.ParseInt(m[3], 10, 63)
	if e1 != nil || e2 != nil || start > end || (m[3] != "*" && (e3 != nil || end >= total)) {
		return fs.ErrInvalid
	}
	length := end - start + 1
	write := func(f *os.File) error {
		n, err := io.Copy(f, io.LimitReader(body, length+1))
		if err == nil && n != length {
			return fs.ErrInvalid
		}
		return err
	}
	if m[3] == "*" {
		// With no final size the only publishable unit is a contiguous prefix.
		if err := root.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return stageFile(root, dest, func(f *os.File) error {
			if start > 0 {
				old, err := root.Open(dest)
				if err != nil {
					return err
				}
				defer old.Close()
				if _, err := io.CopyN(f, old, start); err != nil {
					return fs.ErrInvalid
				}
				if err := write(f); err != nil {
					return err
				}
				if _, err := old.Seek(end+1, io.SeekStart); err != nil {
					return err
				}
				_, err = io.Copy(f, old)
				return err
			}
			if err := write(f); err != nil {
				return err
			}
			old, err := root.Open(dest)
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			defer old.Close()
			same, err := matchesUpload(old, f, true)
			if err != nil || !same {
				return err
			}
			// The prefix is a replay. Retain the suffix uploaded since that request.
			_, err = io.Copy(f, old)
			return err
		})
	}
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	name := filepath.Join(dir, fmt.Sprintf("%019d-%019d-%019d", start, end, total))
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name()[0] == '.' {
			continue
		}
		var lo, hi, size int64
		if _, err := fmt.Sscanf(entry.Name(), "%d-%d-%d", &lo, &hi, &size); err != nil {
			return err
		}
		if total != size || (start <= hi && end >= lo && (start != lo || end != hi)) {
			return fs.ErrInvalid
		}
	}
	if err := stageFile(root, name, write); err != nil {
		return err
	}
	entries, err = fs.ReadDir(root.FS(), filepath.ToSlash(dir))
	if err != nil {
		return err
	}
	var next int64
	var parts []string
	for _, entry := range entries {
		if entry.Name()[0] == '.' {
			continue
		}
		var lo, hi, size int64
		if _, err := fmt.Sscanf(entry.Name(), "%d-%d-%d", &lo, &hi, &size); err != nil {
			return err
		}
		if lo != next {
			return nil
		}
		next = hi + 1
		parts = append(parts, filepath.Join(dir, entry.Name()))
	}
	if next != total {
		return nil
	}
	if err := root.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := stageFile(root, dest, func(f *os.File) error {
		for _, part := range parts {
			if err := copyPart(root, f, part); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return root.RemoveAll(dir)
}
