package artifactcache

import (
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReportStageCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	storage, err := NewStorage(dir)
	require.NoError(t, err)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	interrupted := errors.New("transfer interrupted")
	err = storage.writeStage(root, 1, storage.tempName(1, 0), func(_ *os.File) error {
		// Losing the root between write and rollback makes Remove fail.
		require.NoError(t, root.Close())
		return interrupted
	})
	require.ErrorIs(t, err, interrupted)
	require.ErrorIs(t, err, os.ErrClosed)
}
