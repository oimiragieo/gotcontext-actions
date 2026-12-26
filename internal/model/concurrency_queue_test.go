package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkflowConcurrencyQueue(t *testing.T) {
	for _, tc := range []struct {
		setting string
		ok      bool
	}{
		{"max", true}, {"single", true}, {"other", false}, {"max, cancel-in-progress: true", false},
	} {
		s := "on: push\nconcurrency: {group: deploy, queue: " + tc.setting + "}\njobs:\n  test:\n    runs-on: ubuntu-latest\n    steps:\n      - run: echo ok\n"
		wf, err := ReadWorkflow(strings.NewReader(s), true)
		if !tc.ok {
			require.Error(t, err)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, tc.setting, wf.Concurrency.Queue)
	}
}
