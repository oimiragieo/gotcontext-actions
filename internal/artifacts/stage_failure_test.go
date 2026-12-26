package artifacts

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReportStageCleanupFailure(t *testing.T) {
	dir := t.TempDir()

	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	interrupted := errors.New("transfer interrupted")
	err = stageFile(root, "target", func(_ *os.File) error {
		// Losing the root between write and rollback makes Remove fail.
		require.NoError(t, root.Close())
		return interrupted
	})
	require.ErrorIs(t, err, interrupted)
	require.ErrorIs(t, err, os.ErrClosed)
}
