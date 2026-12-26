package runner

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIPv6RuntimeURL(t *testing.T) {
	t.Setenv("ACTIONS_RUNTIME_TOKEN", "fixture")
	t.Setenv("ACTIONS_RUNTIME_URL", "")
	rc := &RunContext{Config: &Config{ArtifactServerAddr: "::1", ArtifactServerPort: "8000"}}
	env := map[string]string{}
	setActionRuntimeVars(rc, env)
	require.Equal(t, "http://[::1]:8000/", env["ACTIONS_RUNTIME_URL"])
}
