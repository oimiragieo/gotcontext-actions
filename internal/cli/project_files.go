package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

// escapesWorkdir reports whether a file inside workdir resolves, through
// symlinks, to a location outside workdir. Files the user names outside the
// workdir are trusted as given.
func escapesWorkdir(workdir, path string) bool {
	if path == "" {
		return false
	}
	absWorkdir, err := filepath.Abs(workdir)
	if err != nil {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	if rel, err := filepath.Rel(absWorkdir, absPath); err != nil || !filepath.IsLocal(rel) {
		return false
	}
	realPath, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return false
	}
	realWorkdir, err := filepath.EvalSymlinks(absWorkdir)
	if err != nil {
		return true
	}
	rel, err := filepath.Rel(realWorkdir, realPath)
	return err != nil || !filepath.IsLocal(rel)
}

func readProjectEnvs(workdir, path string, envs map[string]string, caseInsensitive bool) error {
	if path == "" {
		return nil
	}
	if escapesWorkdir(workdir, path) {
		log.Warnf("Ignoring %s: it links to a file outside %s", path, workdir)
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	var values map[string]string
	if ext := filepath.Ext(path); ext == ".yml" || ext == ".yaml" {
		err = yaml.Unmarshal(data, &values)
	} else {
		values, err = godotenv.UnmarshalBytes(data)
	}
	if err != nil {
		// Parser errors can include the contents of an input line.
		return fmt.Errorf("invalid environment file %s", path)
	}
	for k, v := range values {
		if caseInsensitive {
			k = strings.ToUpper(k)
		}
		if _, ok := envs[k]; !ok {
			envs[k] = v
		}
	}
	return nil
}
