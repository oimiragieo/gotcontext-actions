package schema

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedSchemas(t *testing.T) {
	for _, get := range []func() *Schema{GetWorkflowSchema, GetActionSchema} {
		s := get()
		require.NotEmpty(t, s.Definitions)
		require.Same(t, s, get())
	}
}

func BenchmarkWorkflowSchema(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		if len(GetWorkflowSchema().Definitions) == 0 {
			b.Fatal("empty schema")
		}
	}
}
