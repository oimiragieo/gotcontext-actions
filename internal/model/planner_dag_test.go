package model

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStageSelection(t *testing.T) {
	w := &Workflow{Jobs: map[string]*Job{}}
	for id, needs := range map[string][]string{
		"root": nil, "a": {"root"}, "b": {"root"}, "end": {"b", "a"},
		"unrelated": {"absent"}, "loop": {"loop"},
	} {
		j := &Job{}
		require.NoError(t, j.RawNeeds.Encode(needs))
		w.Jobs[id] = j
	}
	got, err := createStages(w, "end")
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, []string{"root"}, got[0].GetJobIDs())
	require.Equal(t, []string{"a", "b"}, got[1].GetJobIDs())
	require.Equal(t, []string{"end"}, got[2].GetJobIDs())
	for _, invalid := range []string{"unrelated", "loop"} {
		_, err = createStages(w, invalid)
		require.ErrorContains(t, err, "dependency graph")
	}
	empty, err := createStages(w, "not-in-this-workflow")
	require.NoError(t, err)
	require.Empty(t, empty)
}

func BenchmarkPlanChain(b *testing.B) {
	w := &Workflow{Jobs: map[string]*Job{}}
	for i := range 100 {
		job := &Job{}
		if i > 0 {
			require.NoError(b, job.RawNeeds.Encode(strconv.Itoa(i-1)))
		}
		w.Jobs[strconv.Itoa(i)] = job
	}
	b.ReportAllocs()
	for b.Loop() {
		stages, err := createStages(w, "99")
		if err != nil || len(stages) != 100 {
			b.Fatalf("stages=%d err=%v", len(stages), err)
		}
	}
}
