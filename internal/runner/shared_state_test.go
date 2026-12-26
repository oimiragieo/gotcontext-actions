package runner

import (
	"fmt"
	"sync"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestInheritedValuesRemainLiteral(t *testing.T) {
	const literal = "${{ matrix.os }}"
	job := &model.Job{RawSecrets: yaml.Node{Kind: yaml.ScalarNode, Value: "inherit"}}
	run := &model.Run{Workflow: &model.Workflow{Jobs: map[string]*model.Job{"test": job}}, JobID: "test"}
	cfg := &Config{Workdir: t.TempDir(), Secrets: map[string]string{"VALUE": literal}}
	parent := (&runnerImpl{config: cfg}).newRunContext(t.Context(), run, map[string]interface{}{"os": "linux"})
	child := &RunContext{caller: &caller{runContext: parent}}
	values := getWorkflowSecrets(t.Context(), child)
	require.Equal(t, literal, values["VALUE"])
	values["VALUE"] = "changed"
	require.Equal(t, literal, cfg.Secrets["VALUE"])
}

func TestLocalCacheParallelFetch(t *testing.T) {
	cache := &LocalRepositoryCache{LocalRepositories: map[string]string{"test/repo@main": t.TempDir()}}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			key := fmt.Sprint(i)
			sha, err := cache.Fetch(t.Context(), key, "test/repo", "main", "")
			if err != nil {
				t.Error(err)
				return
			}
			tar, err := cache.GetTarArchive(t.Context(), key, sha, "")
			if err != nil {
				t.Error(err)
				return
			}
			if err := tar.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
