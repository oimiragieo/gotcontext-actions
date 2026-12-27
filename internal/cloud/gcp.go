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
	"unicode"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
)

const (
	gcpMachineType = "e2-standard-4"
	gcpDiskGB      = 50
	gcpUser        = "runner"
	// /var/lib/google is one of the few paths mounted executable on Container-Optimized OS.
	gcpRoot        = "/var/lib/google/gotcontext-actions"
	gcpWindowsRoot = `C:\gca`
)

// gcpBridge is Docker's default bridge address, which no other machine can reach.
const gcpBridge = "172.17.0.1"

var gcpZones = []string{"us-central1-a", "us-central1-b", "us-central1-c", "us-central1-f"}

// gcpStartup makes sshd serve the key this run expects. The metadata it is
// passed through holds no secrets of the workflow, and the key dies with the machine.
// It also lets containers reach a port forwarded to gcpBridge, for the cache.
const gcpStartup = `#!/bin/bash
set -eu
umask 077
f=$(sshd -T | awk '$1 == "hostkey" {print $2; exit}')
echo %s | base64 -d > "$f"
ssh-keygen -y -f "$f" > "$f.pub"
sed -i '1i GatewayPorts clientspecified' /etc/ssh/sshd_config
systemctl restart sshd
iptables -w -I INPUT -i docker0 -p tcp -j ACCEPT
iptables -w -I INPUT -i br-+ -p tcp -j ACCEPT
`

// gcpWindowsStartup does the same on Windows, where the SSH server is only
// installed during the first start.
const gcpWindowsStartup = `$ErrorActionPreference = 'Stop'
$f = 'C:\ProgramData\ssh\ssh_host_ecdsa_key'
for ($i = 0; $i -lt 150 -and -not (Get-Service sshd -ErrorAction SilentlyContinue); $i++) { Start-Sleep 2 }
# Stopped first: sshd reads the key for each connection, and a restart cuts off one that came in between.
Stop-Service sshd
New-Item -ItemType Directory -Force (Split-Path $f) | Out-Null
[IO.File]::WriteAllBytes($f, [Convert]::FromBase64String('%s'))
icacls $f /inheritance:r /grant 'NT AUTHORITY\SYSTEM:F' 'BUILTIN\Administrators:F' | Out-Null
Remove-Item "$f.pub" -ErrorAction SilentlyContinue
Start-Service sshd
`

// GCPProvider runs spot virtual machines through the gcloud CLI, which
// already knows the user's account and project.
type GCPProvider struct {
	Project string // empty for the gcloud default
	// Image selects a Linux project/family built from Container-Optimized OS.
	Image string

	zones  []string // zones where a create was attempted
	gcloud func(ctx context.Context, args ...string) ([]byte, error)
}

// LinuxImage resolves the boot source independently of the project that owns the VM.
func (g *GCPProvider) LinuxImage() (project, family string, err error) {
	if g.Image == "" {
		return "cos-cloud", "cos-stable", nil
	}
	project, family, _ = strings.Cut(g.Image, "/")
	if project == "" || family == "" || strings.Contains(family, "/") || strings.IndexFunc(g.Image, unicode.IsSpace) >= 0 {
		return "", "", fmt.Errorf("--cloud-image %q: want project/family", g.Image)
	}
	return project, family, nil
}

// ResolveProject snapshots the dispatcher's default project at startup.
// Use the returned project for both recovery state and every new provider.
func (g *GCPProvider) ResolveProject(ctx context.Context) (string, error) {
	if g.Project != "" {
		return g.Project, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := g.command(ctx, "config", "get-value", "project")
	if err != nil {
		return "", fmt.Errorf("resolve default Google Cloud project: %w", err)
	}
	project := strings.TrimSpace(string(out))
	if project == "" || project == "(unset)" || strings.ContainsAny(project, " \t\n\r") {
		return "", errors.New("set --cloud-project or configure a default gcloud project")
	}
	return project, nil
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
	imageProject, imageFamily, err := g.LinuxImage()
	if err != nil {
		return Endpoint{}, err
	}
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
	startup := filepath.Join(dir, "startup")
	keys := filepath.Join(dir, "ssh-keys")
	script := gcpStartup
	ep := Endpoint{User: gcpUser, Root: gcpRoot, Bridge: gcpBridge}
	metadata := "enable-oslogin=FALSE,block-project-ssh-keys=TRUE"
	files := "startup-script=" + startup + ",ssh-keys=" + keys
	if m.Windows {
		// The image has no SSH server. This installs it during the first start.
		specialize := filepath.Join(dir, "specialize.cmd")
		if err := os.WriteFile(specialize, []byte("googet -noconfirm=true install google-compute-engine-ssh"), 0o600); err != nil {
			return Endpoint{}, err
		}
		script = gcpWindowsStartup
		ep = Endpoint{User: gcpUser, Root: gcpWindowsRoot, Windows: true}
		imageProject, imageFamily = "windows-cloud", "windows-2022-core"
		metadata += ",enable-windows-ssh=TRUE"
		files = "windows-startup-script-ps1=" + startup + ",ssh-keys=" + keys + ",sysprep-specialize-script-cmd=" + specialize
	}
	if err := os.WriteFile(startup, fmt.Appendf(nil, script, base64.StdEncoding.EncodeToString(m.HostKey)), 0o600); err != nil {
		return Endpoint{}, err
	}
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
			"--metadata="+metadata, "--metadata-from-file="+files,
			"--format=json",
		)
		if err == nil {
			ip, err := gcpAddress(out)
			ep.Addr = ip + ":22"
			return ep, err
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
