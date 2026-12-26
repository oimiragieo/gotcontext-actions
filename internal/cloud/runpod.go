package cloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	runpodAPI     = "https://api.runpod.io/v2"
	runpodMachine = "cpu3g-4"
	// RunPodImage pins the act-latest image tested with the Runpod CPU worker.
	RunPodImage = "catthehacker/ubuntu@sha256:6a02a73c40afee2b08159858a4c57fc1977da4c6f53a2e9b807f7677f16616f1"
	runpodRoot  = "/opt/gotcontext-actions"
	// Every CPU flavor allows at least this much container disk per vCPU.
	runpodDiskPerCPU = 10
	runpodGPUDiskGB  = 50
)

var (
	runpodPollDelay = 3 * time.Second
	runpodCPU       = regexp.MustCompile(`^(cpu[0-9]+[a-z]+)-([0-9]+)$`)
	runpodKey       = regexp.MustCompile(`(?m)^\s*apikey\s*=\s*['"]([^'"]+)['"]`)
)

// runpodStartup is the pod's main process. When timeout ends sshd, the
// container exits and the restart policy terminates the pod. env -i keeps
// Runpod's pod API key out of reach of the workflow.
const runpodStartup = `set -eu
umask 077
mkdir -p /run/sshd /root/.ssh
echo %s | base64 -d > /etc/ssh/gotcontext_actions_key
echo %s | base64 -d > /root/.ssh/authorized_keys
exec env -i PATH="$PATH" timeout %d /usr/sbin/sshd -D -e -h /etc/ssh/gotcontext_actions_key -o PasswordAuthentication=no -o PermitRootLogin=prohibit-password`

// RunPodProvider runs pods through the Runpod REST API. A pod is a container
// without a Docker daemon, so jobs run directly in it.
type RunPodProvider struct {
	APIKey string
	Image  string // empty for RunPodImage

	url string // overridden in tests
}

// RunPodAPIKey reads the key from the environment or from runpodctl's config.
func RunPodAPIKey() (string, error) {
	if key := os.Getenv("RUNPOD_API_KEY"); key != "" {
		return key, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		if config, err := os.ReadFile(filepath.Join(home, ".runpod", "config.toml")); err == nil {
			if match := runpodKey.FindSubmatch(config); match != nil {
				return string(match[1]), nil
			}
		}
	}
	return "", errors.New("--cloud runpod needs RUNPOD_API_KEY, or a key saved with runpodctl config")
}

type runpodPod struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	SSH    struct {
		Direct *struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"direct"`
	} `json:"ssh"`
}

func (r *RunPodProvider) Create(ctx context.Context, m Machine) (Endpoint, error) {
	body, err := r.createRequest(m)
	if err != nil {
		return Endpoint{}, err
	}
	var pod runpodPod
	if err := r.call(ctx, http.MethodPost, "/pods", m.Name, body, &pod); err != nil {
		return Endpoint{}, err
	}
	for {
		switch pod.Status {
		case "EXITED", "ERROR", "TERMINATED":
			return Endpoint{}, fmt.Errorf("pod %s is %s before it was ready; the image must contain bash, timeout and /usr/sbin/sshd", pod.ID, pod.Status)
		}
		if d := pod.SSH.Direct; d != nil && d.Host != "" && d.Port != 0 {
			return Endpoint{Addr: net.JoinHostPort(d.Host, strconv.Itoa(d.Port)), User: "root", Root: runpodRoot}, nil
		}
		if err := sleep(ctx, runpodPollDelay); err != nil {
			return Endpoint{}, fmt.Errorf("pod %s was not ready in time (status %s): %w", pod.ID, pod.Status, err)
		}
		if err := r.call(ctx, http.MethodGet, "/pods/"+pod.ID, "", nil, &pod); err != nil {
			return Endpoint{}, err
		}
	}
}

func (r *RunPodProvider) createRequest(m Machine) (map[string]any, error) {
	image := r.Image
	if image == "" {
		image = RunPodImage
	}
	if m.Type == "" {
		m.Type = runpodMachine
	}
	seconds := int(m.MaxDuration.Seconds())
	encode := base64.StdEncoding.EncodeToString
	body := map[string]any{
		"name":       m.Name,
		"image":      image,
		"entrypoint": []string{"bash", "-c"},
		"cmd":        []string{fmt.Sprintf(runpodStartup, encode(m.HostKey), encode([]byte(m.LoginKey)), seconds)},
		"ports":      []string{"22/tcp"},
		"restarts":   map[string]any{"policy": "NEVER", "terminateOnExit": true},
		// Second line of defence, with room for the image pull. A stopped pod
		// has no volume here, so it costs nothing.
		"stopAt": time.Now().Add(m.MaxDuration + readyTimeout).UTC().Format(time.RFC3339),
	}
	if len(m.Zones) > 0 {
		body["dataCenterIds"] = m.Zones
	}
	if match := runpodCPU.FindStringSubmatch(m.Type); match != nil {
		count, err := strconv.Atoi(match[2])
		if err != nil {
			return nil, err
		}
		body["cpu"] = map[string]any{"id": match[1], "vcpuCount": count}
		body["disk"] = count * runpodDiskPerCPU
	} else if strings.HasPrefix(m.Type, "cpu") {
		return nil, fmt.Errorf("invalid Runpod machine %q, use <flavor>-<vCPUs> such as %s, or a GPU ID", m.Type, runpodMachine)
	} else {
		body["gpu"] = map[string]any{"id": m.Type, "count": 1}
		body["disk"] = runpodGPUDiskGB
	}
	if m.DiskGB > 0 {
		body["disk"] = m.DiskGB
	}
	return body, nil
}

// matchingPods takes a complete snapshot before issuing deletes. Mutating
// the listing mid-scan could otherwise skip pods on later pages.
func (r *RunPodProvider) matchingPods(ctx context.Context, name string) ([]string, error) {
	var ids []string
	seen := map[string]bool{}
	for path := "/pods"; ; {
		var list struct {
			Pods       []runpodPod `json:"pods"`
			Pagination struct {
				Next string `json:"nextCursor"`
			} `json:"pagination"`
		}
		if err := r.call(ctx, http.MethodGet, path, "", nil, &list); err != nil {
			return nil, err
		}
		if list.Pods == nil {
			return nil, errors.New("Runpod response missing pods")
		}
		for _, pod := range list.Pods {
			if pod.Name == name && pod.Status != "TERMINATED" {
				ids = append(ids, pod.ID)
			}
		}
		cursor := list.Pagination.Next
		if cursor == "" {
			return ids, nil
		}
		if seen[cursor] {
			return nil, errors.New("Runpod pagination repeated a cursor")
		}
		seen[cursor] = true
		path = "/pods?cursor=" + url.QueryEscape(cursor)
	}
}

// Delete finds pods by name, because a create that failed may not have
// returned an ID. It returns once the API no longer lists the pod.
func (r *RunPodProvider) Delete(ctx context.Context, name string) error {
	for {
		ids, err := r.matchingPods(ctx, name)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
		}
		for _, id := range ids {
			var status *runpodError
			if err := r.call(ctx, http.MethodDelete, "/pods/"+id, "", nil, nil); err != nil &&
				(!errors.As(err, &status) || status.code != http.StatusNotFound) {
				return fmt.Errorf("pod %s: %w", id, err)
			}
		}

		if err := sleep(ctx, runpodPollDelay); err != nil {
			return err
		}
	}
}

type runpodError struct {
	code   int
	detail string
}

func (e *runpodError) Error() string {
	return fmt.Sprintf("Runpod API: HTTP %d: %s", e.code, e.detail)
}

// call retries rate limits, server errors and lost responses. Every request is
// safe to repeat: creates carry an idempotency key.
func (r *RunPodProvider) call(ctx context.Context, method, path, idempotencyKey string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
	}
	var err error
	for attempt := range 4 {
		if attempt > 0 {
			if sleep(ctx, time.Duration(attempt)*runpodPollDelay) != nil {
				return errors.Join(ctx.Err(), err)
			}
		}
		err = r.callOnce(ctx, method, path, idempotencyKey, body, out)
		var status *runpodError
		if err == nil || errors.As(err, &status) && status.code < 500 && status.code != http.StatusTooManyRequests {
			return err
		}
	}
	return err
}

func (r *RunPodProvider) callOnce(ctx context.Context, method, path, idempotencyKey string, body []byte, out any) error {
	base := r.url
	if base == "" {
		base = runpodAPI
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
	req.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		req.Header.Set("Idempotency-Key", idempotencyKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var problem struct {
			Detail string   `json:"detail"`
			Errors []string `json:"errors"`
		}
		_ = json.Unmarshal(data, &problem)
		return &runpodError{code: resp.StatusCode, detail: strings.Join(append([]string{problem.Detail}, problem.Errors...), " ")}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(data, out)
}
