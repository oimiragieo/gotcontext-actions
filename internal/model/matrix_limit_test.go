package model

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func sparseMatrix(t testing.TB, n int) *Job {
	t.Helper()
	axes := map[string][]any{}
	for i := range n {
		key := fmt.Sprintf("axis%02d", i)
		axes[key] = []any{0, 1}
		if i >= 8 {
			axes["exclude"] = append(axes["exclude"], map[string]any{key: 1})
		}
	}
	job := &Job{Strategy: &Strategy{}}
	require.NoError(t, job.Strategy.RawMatrix.Encode(axes))
	return job
}

func TestMatrixLimit(t *testing.T) {
	for _, n := range []int{8, 12, 64} {
		job := sparseMatrix(t, n)
		cells, err := job.GetMatrixes()
		require.NoError(t, err)
		require.Len(t, cells, 256)
	}
	for _, n := range []int{256, 257} {
		values := make([]any, n)
		includes := make([]any, n)
		for i := range values {
			values[i] = i
			includes[i] = map[string]any{"os": i}
		}
		for _, axes := range []map[string][]any{
			{"os": values},
			{"include": includes},
			{"os": values[:255], "include": includes},
		} {
			job := &Job{Strategy: &Strategy{}}
			require.NoError(t, job.Strategy.RawMatrix.Encode(axes))
			cells, err := job.GetMatrixes()
			if n > 256 {
				require.ErrorContains(t, err, "256")
				require.Nil(t, cells)
			} else {
				require.NoError(t, err)
				require.Len(t, cells, 256)
			}
		}
	}
}

func BenchmarkSparseMatrix(b *testing.B) {
	job := sparseMatrix(b, 12)
	b.ReportAllocs()
	for b.Loop() {
		cells, err := job.GetMatrixes()
		if err != nil || len(cells) != 256 {
			b.Fatalf("cells=%d error=%v", len(cells), err)
		}
	}
}
