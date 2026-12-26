package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestInvalidMatrixEntries(t *testing.T) {
	for _, doc := range []string{"include: [42]", "include: [[false]]", "exclude: [42]", "exclude: [null]", "exclude: x", "include: {key: val}", "os: invalid"} {
		t.Run(doc, func(t *testing.T) {
			job := &Job{Strategy: &Strategy{}}
			var root yaml.Node
			require.NoError(t, yaml.Unmarshal([]byte(doc), &root))
			job.Strategy.RawMatrix = *root.Content[0]
			cells, err := job.GetMatrixes()
			require.ErrorContains(t, err, "matrix")
			require.Nil(t, cells)
		})
	}
}
