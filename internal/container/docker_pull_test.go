package container

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/docker/cli/cli/config"

	log "github.com/sirupsen/logrus"
	assert "github.com/stretchr/testify/assert"
)

func init() {
	log.SetLevel(log.DebugLevel)
}

func TestCleanImage(t *testing.T) {
	tables := []struct {
		imageIn  string
		imageOut string
	}{
		{"myhost.com/foo/bar", "myhost.com/foo/bar"},
		{"localhost:8000/canonical/ubuntu", "localhost:8000/canonical/ubuntu"},
		{"localhost/canonical/ubuntu:latest", "localhost/canonical/ubuntu:latest"},
		{"localhost:8000/canonical/ubuntu:latest", "localhost:8000/canonical/ubuntu:latest"},
		{"ubuntu", "docker.io/library/ubuntu"},
		{"ubuntu:18.04", "docker.io/library/ubuntu:18.04"},
		{"cibuilds/hugo:0.53", "docker.io/cibuilds/hugo:0.53"},
	}

	for _, table := range tables {
		imageOut := cleanImage(context.Background(), table.imageIn)
		assert.Equal(t, table.imageOut, imageOut)
	}
}

func TestGetImagePullOptions(t *testing.T) {
	ctx := context.Background()

	// An empty config still lets Docker discover the host's credential helper.
	empty := t.TempDir()
	t.Setenv("PATH", empty)
	original := config.Dir()
	t.Cleanup(func() { config.SetDir(original) })
	config.SetDir(empty)

	options, err := getImagePullOptions(ctx, NewDockerPullExecutorInput{})
	assert.Nil(t, err, "Failed to create ImagePullOptions")
	assertRegistryAuth(t, "", options.RegistryAuth)

	options, err = getImagePullOptions(ctx, NewDockerPullExecutorInput{
		Image:    "",
		Username: "username",
		Password: "password",
	})
	assert.Nil(t, err, "Failed to create ImagePullOptions")
	assertRegistryAuth(t, "eyJ1c2VybmFtZSI6InVzZXJuYW1lIiwicGFzc3dvcmQiOiJwYXNzd29yZCJ9", options.RegistryAuth)

	config.SetDir("testdata/docker-pull-options")

	options, err = getImagePullOptions(ctx, NewDockerPullExecutorInput{
		Image: "nektos/act",
	})
	assert.Nil(t, err, "Failed to create ImagePullOptions")
	assertRegistryAuth(t, "eyJ1c2VybmFtZSI6InVzZXJuYW1lIiwicGFzc3dvcmQiOiJwYXNzd29yZFxuIiwic2VydmVyYWRkcmVzcyI6Imh0dHBzOi8vaW5kZXguZG9ja2VyLmlvL3YxLyJ9", options.RegistryAuth)
}

type authFailure struct{ strings.Builder }

func (f *authFailure) Errorf(format string, args ...any) {
	fmt.Fprintf(&f.Builder, format, args...)
}

func TestRegistryAuthFailureIsPrivate(t *testing.T) {
	var failure authFailure
	assertRegistryAuth(&failure, "expected-sentinel", "actual-sentinel")
	if failure.Len() == 0 || strings.Contains(failure.String(), "sentinel") {
		t.Fatal("registry auth mismatches must fail without disclosing either value")
	}
}

func assertRegistryAuth(t assert.TestingT, want, got string) {
	if want != got {
		t.Errorf("unexpected registry authentication")
	}
}
