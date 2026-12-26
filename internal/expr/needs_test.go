package expr

import (
	"strconv"
	"testing"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
	"github.com/stretchr/testify/require"
)

func diamond(t testing.TB, depth int) *interperterImpl {
	t.Helper()
	w := &model.Workflow{Jobs: map[string]*model.Job{"root": {Result: "success"}}}
	parents := []string{"root"}
	for i := range depth {
		ids := []string{"a" + strconv.Itoa(i), "b" + strconv.Itoa(i)}
		for _, id := range ids {
			job := &model.Job{Result: "success"}
			require.NoError(t, job.RawNeeds.Encode(parents))
			w.Jobs[id] = job
		}
		parents = ids
	}
	tip := &model.Job{}
	require.NoError(t, tip.RawNeeds.Encode(parents))
	w.Jobs["tip"] = tip
	return &interperterImpl{config: Config{Run: &model.Run{Workflow: w, JobID: "tip"}}}
}

func TestTransitiveNeedsVisitOnce(t *testing.T) {
	impl := diamond(t, 3)
	run := impl.config.Run
	require.ElementsMatch(t, []string{"root", "a0", "b0", "a1", "b1", "a2", "b2"}, impl.getNeedsTransitive(run.Job()))
	ok, err := impl.jobSuccess()
	require.NoError(t, err)
	require.True(t, ok)
	run.Workflow.Jobs["root"].Result = "failure"
	failed, err := impl.jobFailure()
	require.NoError(t, err)
	require.True(t, failed)
}

func BenchmarkDiamondNeeds(b *testing.B) {
	impl := diamond(b, 8)
	b.ReportAllocs()
	for b.Loop() {
		ok, err := impl.jobSuccess()
		if !ok || err != nil {
			b.Fatalf("ok=%v err=%v", ok, err)
		}
	}
}
