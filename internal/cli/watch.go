package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path/filepath"
	"time"

	gitignore "github.com/sabhiram/go-gitignore"
	log "github.com/sirupsen/logrus"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
)

type watchedFile struct {
	mtime time.Time
	size  int64
	mode  fs.FileMode
}

func snapshot(ctx context.Context, dir string) (map[string]watchedFile, error) {
	ignore, err := gitignore.CompileIgnoreFile(filepath.Join(dir, ".gitignore"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("load .gitignore: %w", err)
	}
	files := make(map[string]watchedFile)
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) && path != dir {
			return nil // a file disappeared during the scan
		}
		if err != nil || path == dir {
			return err
		}
		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		name = filepath.ToSlash(name)
		if entry.IsDir() {
			if entry.Name() == ".git" || (ignore != nil && ignore.MatchesPath(name+"/")) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() == ".git" || (ignore != nil && ignore.MatchesPath(name)) {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		files[name] = watchedFile{info.ModTime(), info.Size(), info.Mode()}
		return nil
	})
	return files, err
}

func watchAndRun(ctx context.Context, dir string, run common.Executor) error {
	watchCtx, cancel := common.EarlyCancelContext(ctx)
	defer cancel()
	var previous map[string]watchedFile
	for {
		current, err := snapshot(watchCtx, dir)
		if watchCtx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if previous == nil || !maps.Equal(previous, current) {
			if err := run(ctx); err != nil {
				return err
			}
			previous = current
		}
		log.Debugf("Watching %s for changes", dir)
		select {
		case <-watchCtx.Done():
			return nil
		case <-time.After(2 * time.Second):
		}
	}
}
