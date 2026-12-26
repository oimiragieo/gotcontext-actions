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
	part, err := parseLegacyRange(header)
	if err != nil {
		return err
	}
	if part.total < 0 {
		// With no final size the only publishable unit is a contiguous prefix.
		if err := root.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		return stageFile(root, dest, func(f *os.File) error { return part.writePrefix(root, dest, f, body) })
	}
	if err := root.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := part.checkOverlap(root, dir); err != nil {
		return err
	}
	name := filepath.Join(dir, fmt.Sprintf("%019d-%019d-%019d", part.start, part.end, part.total))
	if err := stageFile(root, name, func(f *os.File) error { return part.write(f, body) }); err != nil {
		return err
	}
	return assembleLegacy(root, dir, dest, part.total)
}

type legacyChunk struct{ start, end, total int64 }

func parseLegacyRange(header string) (legacyChunk, error) {
	m := legacyRange.FindStringSubmatch(header)
	if m == nil {
		return legacyChunk{}, fs.ErrInvalid
	}
	start, e1 := strconv.ParseInt(m[1], 10, 63)
	end, e2 := strconv.ParseInt(m[2], 10, 63)
	if e1 != nil || e2 != nil || start > end {
		return legacyChunk{}, fs.ErrInvalid
	}
	chunk := legacyChunk{start: start, end: end, total: -1}
	if m[3] != "*" {
		size, err := strconv.ParseInt(m[3], 10, 63)
		if err != nil || end >= size {
			return legacyChunk{}, fs.ErrInvalid
		}
		chunk.total = size
	}
	return chunk, nil
}

func (part legacyChunk) write(f *os.File, body io.Reader) error {
	length := part.end - part.start + 1
	n, err := io.Copy(f, io.LimitReader(body, length+1))
	if err == nil && n != length {
		return fs.ErrInvalid
	}
	return err
}

func (part legacyChunk) writePrefix(root *os.Root, dest string, f *os.File, body io.Reader) error {
	if part.start > 0 {
		old, err := root.Open(dest)
		if err != nil {
			return err
		}
		defer old.Close()
		if _, err := io.CopyN(f, old, part.start); err != nil {
			return fs.ErrInvalid
		}
		if err := part.write(f, body); err != nil {
			return err
		}
		if _, err := old.Seek(part.end+1, io.SeekStart); err != nil {
			return err
		}
		_, err = io.Copy(f, old)
		return err
	}
	if err := part.write(f, body); err != nil {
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
}

func (part legacyChunk) checkOverlap(root *os.Root, dir string) error {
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
		if part.total != size || (part.start <= hi && part.end >= lo && (part.start != lo || part.end != hi)) {
			return fs.ErrInvalid
		}
	}

	return nil
}

func assembleLegacy(root *os.Root, dir, dest string, total int64) error {
	entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(dir))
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
