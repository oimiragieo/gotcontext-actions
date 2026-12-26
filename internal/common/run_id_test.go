package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseRunID(t *testing.T) {
	for _, v := range []string{"", "0", "01", "+1", "-1", " 1", "id", "9223372036854775808"} {
		_, err := ParseRunID(v)
		require.Error(t, err, v)
	}
	for _, v := range []string{"1", "42", "9223372036854775807"} {
		id, err := ParseRunID(v)
		require.NoError(t, err)
		require.Positive(t, id)
	}
}
