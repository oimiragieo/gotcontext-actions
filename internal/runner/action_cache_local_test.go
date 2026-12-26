package runner

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

func localActionRepo(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "config"))
	// Advertise the same exact-SHA fetch capability as the hosted remote.
	// Only git subprocesses in this test see this option.
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "uploadpack.allowReachableSHA1InWant")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")
	root := filepath.ToSlash(t.TempDir())
	repo := root + "/org/action"
	fixtureGit(t, root, "", "init", "--initial-branch=main", repo)
	updateAction(t, repo, "one")
	return root, repo
}

func updateAction(t *testing.T, repo, body string) {
	t.Helper()
	fixtureEntry(t, repo, "100644", ".github/workflows/test.yml", body)
	fixtureEntry(t, repo, "100644", "js/file", body)
	fixtureGit(t, repo, "", "commit", "-m", body)
}

func TestOfflineCacheNeverContactsRemote(t *testing.T) {
	_, repo := localActionRepo(t)
	online := GoGitActionCache{Path: t.TempDir()}
	offline := GoGitActionCacheOfflineMode{Parent: online}
	ctx := t.Context()
	var requests atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); http.NotFound(w, r) }))
	defer s.Close()
	_, err := offline.Fetch(ctx, "cold", s.URL, "main", "")
	require.Error(t, err)
	require.Zero(t, requests.Load())
	want, err := online.Fetch(ctx, "warm", repo, "main", "")
	require.NoError(t, err)
	updateAction(t, repo, "two")
	got, err := offline.Fetch(ctx, "warm", repo, "main", "")
	require.NoError(t, err)
	require.Equal(t, want, got)
	next, err := online.Fetch(ctx, "warm", repo, "main", "")
	require.NoError(t, err)
	require.NotEqual(t, want, next)
	got, err = offline.Fetch(ctx, "warm", repo, "main", "")
	require.NoError(t, err)
	require.Equal(t, next, got)
}

func TestReusableCheckoutRefreshesOnlineOnly(t *testing.T) {
	root, repo := localActionRepo(t)
	rc := &RunContext{Config: &Config{Workdir: repo, Env: map[string]string{"GITHUB_SERVER_URL": root, "GITHUB_REPOSITORY": "org/action", "GITHUB_REF": "refs/heads/main", "SHA_REF": "fixture"}}, Run: &model.Run{Workflow: &model.Workflow{}, JobID: "test"}}
	target := filepath.Join(t.TempDir(), "cache")
	clone := cloneIfRequired(rc, remoteReusableWorkflow{Org: "org", Repo: "action", Ref: "main"}, target)
	check := func(want string) {
		t.Helper()
		require.NoError(t, clone(t.Context()))
		data, err := os.ReadFile(filepath.Join(target, ".github/workflows/test.yml"))
		require.NoError(t, err)
		require.Equal(t, want, string(data))
	}
	check("one")
	updateAction(t, repo, "two")
	rc.Config.ActionOfflineMode = true
	check("one")
	rc.Config.ActionOfflineMode = false
	check("two")
}
