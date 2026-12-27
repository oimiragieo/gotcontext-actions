package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testMachine() Machine {
	return Machine{Name: "gca-test", MaxDuration: 30 * time.Minute, HostKey: []byte("host"), LoginKey: "login"}
}

func TestGCPCreateFallsBackToTheNextZone(t *testing.T) {
	var calls [][]string
	g := &GCPProvider{Project: "proj", gcloud: func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch {
		case args[2] == "delete" && slices.Contains(args, "--zone=a"):
			return nil, errors.New("The resource 'gca-test' was not found")
		case args[2] == "create" && slices.Contains(args, "--zone=a"):
			return nil, errors.New("ZONE_RESOURCE_POOL_EXHAUSTED")
		case args[2] == "create":
			for _, arg := range args {
				if rest, ok := strings.CutPrefix(arg, "--metadata-from-file=startup-script="); ok {
					script, err := os.ReadFile(strings.Split(rest, ",ssh-keys=")[0])
					require.NoError(t, err)
					assert.Contains(t, string(script), "aG9zdA==")
				}
			}
			return []byte(`[{"networkInterfaces":[{"accessConfigs":[{"natIP":"192.0.2.1"}]}]}]`), nil
		}
		return nil, nil
	}}
	m := testMachine()
	m.Zones = []string{"a", "b", "c"}
	ep, err := g.Create(context.Background(), m)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.1:22", ep.Addr)
	require.Len(t, calls, 2)
	for _, want := range []string{
		"--provisioning-model=SPOT", "--instance-termination-action=DELETE", "--max-run-duration=1800s",
		"--no-service-account", "--no-scopes", "--project=proj",
		"--image-project=cos-cloud", "--image-family=cos-stable",
	} {
		assert.Contains(t, calls[1], want)
	}

	calls = nil
	require.NoError(t, g.Delete(context.Background(), m.Name))
	assert.Len(t, calls, 2, "every zone where a create was attempted is cleaned up")
}

func TestGCPCreateBootsTheGivenImage(t *testing.T) {
	var create []string
	g := &GCPProvider{Project: "compute", Image: "proj/runners", gcloud: func(_ context.Context, args ...string) ([]byte, error) {
		if args[2] == "create" {
			create = args
		}
		return []byte(`[{"networkInterfaces":[{"accessConfigs":[{"natIP":"192.0.2.1"}]}]}]`), nil
	}}
	_, err := g.Create(t.Context(), testMachine())
	require.NoError(t, err)
	assert.Contains(t, create, "--image-project=proj")
	assert.Contains(t, create, "--image-family=runners")
	assert.Contains(t, create, "--project=compute")

	m := testMachine()
	m.Windows = true
	ep, err := g.Create(t.Context(), m)
	require.NoError(t, err)
	require.True(t, ep.Windows)
	assert.Contains(t, create, "--image-project=windows-cloud")
	assert.Contains(t, create, "--image-family=windows-2022-core")
	assert.NotContains(t, create, "--image-family=runners")

	create = nil
	g.Image = "proj/runners/extra"
	_, err = g.Create(t.Context(), testMachine())
	assert.ErrorContains(t, err, "want project/family")
	assert.Empty(t, create)
}

func TestGCPDeleteFindsAMachineOfAnEarlierProcess(t *testing.T) {
	var calls [][]string
	g := &GCPProvider{gcloud: func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, args)
		if args[2] == "list" {
			return []byte("us-central1-b\n"), nil
		}
		return nil, nil
	}}
	require.NoError(t, g.Delete(context.Background(), "gca-old"))
	require.Len(t, calls, 2)
	assert.Contains(t, calls[0], "--filter=name=gca-old")
	assert.Contains(t, calls[1], "--zone=us-central1-b")
}

func TestGCPCreateStopsOnOtherErrors(t *testing.T) {
	calls := 0
	g := &GCPProvider{gcloud: func(context.Context, ...string) ([]byte, error) {
		calls++
		return nil, errors.New("permission denied")
	}}
	_, err := g.Create(context.Background(), testMachine())
	require.ErrorContains(t, err, "permission denied")
	assert.Equal(t, 1, calls)
	assert.Error(t, g.Delete(context.Background(), "gca-test"))
}

func TestRunPodLifecycle(t *testing.T) {
	oldPoll := runpodPollDelay
	defer func() { runpodPollDelay = oldPoll }()
	runpodPollDelay = time.Millisecond
	pods := map[string]string{"other": "someone-elses-pod"}
	polls, failures := 0, 1
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer key", r.Header.Get("Authorization"))
		if failures > 0 {
			failures--
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /pods":
			assert.Equal(t, "gca-test", r.Header.Get("Idempotency-Key"))
			var body map[string]any
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			assert.Equal(t, map[string]any{"policy": "NEVER", "terminateOnExit": true}, body["restarts"])
			assert.Equal(t, map[string]any{"id": "cpu3g", "vcpuCount": 4.0}, body["cpu"])
			assert.Equal(t, 40.0, body["disk"])
			assert.NotEmpty(t, body["stopAt"])
			assert.Contains(t, body["cmd"].([]any)[0], "timeout 1800 /usr/sbin/sshd")
			pods["p1"] = "gca-test"
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"p1","status":"PROVISIONING","ssh":{"direct":null}}`))
		case "GET /pods/p1":
			polls++
			if polls < 3 {
				_, _ = w.Write([]byte(`{"id":"p1","status":"STARTING","ssh":{"direct":null}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"p1","status":"RUNNING","ssh":{"direct":{"host":"192.0.2.2","port":10022}}}`))
		case "GET /pods":
			list := []map[string]string{}
			for id, name := range pods {
				list = append(list, map[string]string{"id": id, "name": name, "status": "RUNNING"})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"pods": list})
		case "DELETE /pods/p1":
			delete(pods, "p1")
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
	}))
	defer server.Close()

	p := &RunPodProvider{APIKey: "key", url: server.URL}
	ep, err := p.Create(context.Background(), testMachine())
	require.NoError(t, err)
	assert.Equal(t, Endpoint{Addr: "192.0.2.2:10022", User: "root", Root: runpodRoot}, ep)
	require.NoError(t, p.Delete(context.Background(), "gca-test"))
	assert.Equal(t, map[string]string{"other": "someone-elses-pod"}, pods)
}

func TestRunPodImage(t *testing.T) {
	p := &RunPodProvider{}
	body, err := p.createRequest(testMachine())
	require.NoError(t, err)
	assert.Regexp(t, "^catthehacker/ubuntu@sha256:[0-9a-f]{64}$", body["image"])
	assert.Equal(t, RunPodImage, body["image"])

	p.Image = "example/worker:custom"
	body, err = p.createRequest(testMachine())
	require.NoError(t, err)
	assert.Equal(t, p.Image, body["image"])
}

func TestRunPodMachineTypes(t *testing.T) {
	p := &RunPodProvider{}
	m := testMachine()
	m.Type = "NVIDIA GeForce RTX 4090"
	body, err := p.createRequest(m)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": m.Type, "count": 1}, body["gpu"])
	assert.NotContains(t, body, "cpu")

	m.Type = "cpu3g"
	_, err = p.createRequest(m)
	assert.Error(t, err)
}

func TestRunPodAPIKey(t *testing.T) {
	t.Setenv("RUNPOD_API_KEY", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	_, err := RunPodAPIKey()
	require.Error(t, err)
	require.NoError(t, os.Mkdir(home+"/.runpod", 0o700))
	require.NoError(t, os.WriteFile(home+"/.runpod/config.toml", []byte("apiurl = 'x'\napikey = 'from-file'\n"), 0o600))
	key, err := RunPodAPIKey()
	require.NoError(t, err)
	assert.Equal(t, "from-file", key)
	t.Setenv("RUNPOD_API_KEY", "from-env")
	key, err = RunPodAPIKey()
	require.NoError(t, err)
	assert.Equal(t, "from-env", key)
}
