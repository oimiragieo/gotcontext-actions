package common

import (
	"context"
	"errors"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestParallelStopsBeforeNextTask(t *testing.T) {
	fail := errors.New("failed")
	runs := 0
	exec := NewParallelFailFastExecutor(1, func(context.Context) error { return Warningf("warning") }, func(context.Context) error { return fail }, func(context.Context) error { runs++; return nil })
	require.ErrorIs(t, exec(t.Context()), fail)
	require.Zero(t, runs)
}
