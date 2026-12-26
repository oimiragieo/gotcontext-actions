package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/stretchr/testify/require"
)

func TestPlanSummaries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "summary.md")
	cfg := &Config{StepSummaryFile: path}
	for _, parallel := range []int{1, 2} {
		var jobs []common.Executor
		for i, name := range []string{"first", "second"} {
			jobs = append(jobs, func(ctx context.Context) error {
				rc := &RunContext{Config: cfg, Name: name, stepSummaries: map[string]string{"z": name + "-start", "a": name + "-end"}, summaryOrder: []string{"z", "a"}}
				printStepSummaries(summaryPosition(ctx, i), rc)
				return nil
			})
		}
		run := withSummaryFile(path, common.NewParallelExecutor(parallel, jobs...))
		require.NoError(t, run(t.Context()))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		text := string(data)
		previous := -1
		for _, needle := range []string{"first-start", "first-end", "second-start", "second-end"} {
			require.Equal(t, 1, strings.Count(text, needle))
			require.Greater(t, strings.Index(text, needle), previous)
			previous = strings.Index(text, needle)
		}
	}
}
