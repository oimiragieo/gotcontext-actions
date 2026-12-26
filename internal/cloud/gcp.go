package cloud

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
)

const (
	gcpMachineType = "e2-standard-4"
	gcpDiskGB      = 50
	gcpUser        = "runner"
	// /var/lib/google is one of the few paths mounted executable on Container-Optimized OS.
	gcpRoot = "/var/lib/google/gotcontext-actions"
)

var gcpZones = []string{"us-central1-a", "us-central1-b", "us-central1-c", "us-central1-f"}

// gcpStartup makes sshd serve the key this run expects. The metadata it is
// passed through holds no secrets of the workflow, and the key dies with the machine.
const gcpStartup = `#!/bin/bash
set -eu
umask 077
f=$(sshd -T | awk '$1 == "hostkey" {print $2; exit}')
echo %s | base64 -d > "$f"
ssh-keygen -y -f "$f" > "$f.pub"
systemctl restart sshd
`

// GCPProvider runs spot virtual machines through the gcloud CLI, which
// already knows the user's account and project.
type GCPProvider struct {
	Project string // empty for the gcloud default
	// Image is the boot image as "project/family", empty for Container-Optimized OS.
	// It must be built from Container-Optimized OS: the startup script and the paths depend on it.
	Image string

	zones  []string // zones where a create was attempted
	gcloud func(ctx context.Context, args ...string) ([]byte, error)
}

func (g *GCPProvider) command(ctx context.Context, args ...string) ([]byte, error) {
	if g.Project != "" {
		args = append(args, "--project="+g.Project)
	}
	args = append(args, "--quiet")
	if g.gcloud != nil {
		return g.gcloud(ctx, args...)
	}
	bin, err := exec.LookPath("gcloud")
	if err != nil {
		return nil, fmt.Errorf("--cloud gcp needs the gcloud CLI, see https://cloud.google.com/sdk/docs/install: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	// gcloud starts child processes that keep the pipes open after a kill.
	cmd.WaitDelay = 10 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gcloud %s: %w: %s", strings.Join(args[:min(3, len(args))], " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

func (g *GCPProvider) Create(ctx context.Context, m Machine) (Endpoint, error) {
	// Checked before a zone is recorded, so a missing CLI is not reported as a machine that may be billing.
	if g.gcloud == nil {
		if _, err := exec.LookPath("gcloud"); err != nil {
			return Endpoint{}, fmt.Errorf("--cloud gcp needs the gcloud CLI, see https://cloud.google.com/sdk/docs/install: %w", err)
		}
	}
	dir, err := os.MkdirTemp("", "gotcontext-actions-")
	if err != nil {
		return Endpoint{}, err
	}
	defer os.RemoveAll(dir)
	startup := filepath.Join(dir, "startup.sh")
	if err := os.WriteFile(startup, fmt.Appendf(nil, gcpStartup, base64.StdEncoding.EncodeToString(m.HostKey)), 0o600); err != nil {
		return Endpoint{}, err
	}
	keys := filepath.Join(dir, "ssh-keys")
	if err := os.WriteFile(keys, []byte(gcpUser+":"+m.LoginKey), 0o600); err != nil {
		return Endpoint{}, err
	}

	if m.Type == "" {
		m.Type = gcpMachineType
	}
	if m.DiskGB == 0 {
		m.DiskGB = gcpDiskGB
	}
	zones := m.Zones
	if len(zones) == 0 {
		zones = gcpZones
	}
	imageProject, imageFamily := "cos-cloud", "cos-stable"
	if g.Image != "" {
		var ok bool
		if imageProject, imageFamily, ok = strings.Cut(g.Image, "/"); !ok || imageProject == "" || imageFamily == "" {
			return Endpoint{}, fmt.Errorf("--cloud-image %q: want project/family", g.Image)
		}
	}
	for _, zone := range zones {
		g.zones = append(g.zones, zone)
		var out []byte
		out, err = g.command(ctx, "compute", "instances", "create", m.Name,
			"--zone="+zone,
			"--machine-type="+m.Type,
			"--provisioning-model=SPOT",
			"--instance-termination-action=DELETE",
			fmt.Sprintf("--max-run-duration=%ds", int(m.MaxDuration.Seconds())),
			"--image-family="+imageFamily,
			"--image-project="+imageProject,
			fmt.Sprintf("--boot-disk-size=%dGB", m.DiskGB),
			"--boot-disk-type=pd-balanced",
			"--labels="+Label+"=ephemeral",
			// Workflow code must not reach the project through the metadata server.
			"--no-service-account", "--no-scopes",
			"--metadata=enable-oslogin=FALSE,block-project-ssh-keys=TRUE",
			"--metadata-from-file=startup-script="+startup+",ssh-keys="+keys,
			"--format=json",
		)
		if err == nil {
			ip, err := gcpAddress(out)
			return Endpoint{Addr: ip + ":22", User: gcpUser, Root: gcpRoot}, err
		}
		if !gcpNoCapacity(err) {
			break
		}
		common.Logger(ctx).Warnf("No spot capacity for %s in %s", m.Type, zone)
	}
	return Endpoint{}, err
}

func gcpNoCapacity(err error) bool {
	return strings.Contains(err.Error(), "ZONE_RESOURCE_POOL_EXHAUSTED") ||
		strings.Contains(err.Error(), "does not have enough resources")
}

func gcpAddress(out []byte) (string, error) {
	var instances []struct {
		NetworkInterfaces []struct {
			AccessConfigs []struct {
				NatIP string `json:"natIP"`
			} `json:"accessConfigs"`
		} `json:"networkInterfaces"`
	}
	if err := json.Unmarshal(out, &instances); err != nil {
		return "", fmt.Errorf("parse gcloud output: %w", err)
	}
	for _, instance := range instances {
		for _, nic := range instance.NetworkInterfaces {
			for _, access := range nic.AccessConfigs {
				if access.NatIP != "" {
					return access.NatIP, nil
				}
			}
		}
	}
	return "", errors.New("the machine has no external IP address")
}

func (g *GCPProvider) Delete(ctx context.Context, name string) error {
	zones := g.zones
	if len(zones) == 0 {
		// A machine of an earlier process: ask where it is.
		out, err := g.command(ctx, "compute", "instances", "list", "--filter=name="+name, "--format=value(zone.basename())")
		if err != nil {
			return err
		}
		zones = strings.Fields(string(out))
	}
	var errs []error
	for _, zone := range zones {
		_, err := g.command(ctx, "compute", "instances", "delete", name, "--zone="+zone)
		if err != nil && !strings.Contains(err.Error(), "was not found") {
			errs = append(errs, fmt.Errorf("zone %s: %w", zone, err))
		}
	}
	return errors.Join(errs...)
}
