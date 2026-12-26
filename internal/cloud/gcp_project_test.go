package cloud

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDispatcherResolveProject(t *testing.T) {
	g := &GCPProvider{Project: "chosen", gcloud: func(context.Context, ...string) ([]byte, error) {
		t.Fatal("explicit project must skip lookup")
		return nil, nil
	}}
	project, err := g.ResolveProject(t.Context())
	require.NoError(t, err)
	require.Equal(t, "chosen", project)
	g.Project = ""
	for _, value := range []string{"one\r\n", "two\n", "(unset)\n", "", "one\ntwo"} {
		g.gcloud = func(ctx context.Context, args ...string) ([]byte, error) {
			require.Equal(t, []string{"config", "get-value", "project", "--quiet"}, args)
			_, limited := ctx.Deadline()
			require.True(t, limited)
			return []byte(value), nil
		}
		project, err = g.ResolveProject(t.Context())
		switch value {
		case "one\r\n", "two\n":
			require.NoError(t, err)
			require.Equal(t, value[:3], project)
		default:
			require.Error(t, err)
			require.Empty(t, project)
		}
	}
	failure := errors.New("config unavailable")
	g.gcloud = func(context.Context, ...string) ([]byte, error) { return nil, failure }
	_, err = g.ResolveProject(t.Context())
	require.ErrorIs(t, err, failure)
}
