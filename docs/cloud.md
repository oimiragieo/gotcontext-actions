# Run workflows on a cloud machine

`--cloud` runs a workflow on a machine that exists only for that run. The
machine is created, the repository is uploaded, the workflow runs, the
artifacts come back, and the machine is deleted.

```sh
gotcontext-actions push --cloud gcp
gotcontext-actions push --cloud runpod
```

Everything else on the command line works as it does locally: the event
name, `-j`, `-W`, `--matrix`, `-s`, `--env`, `-P` and so on. A flag that
cannot work on a remote machine, such as `--watch`, is refused before
anything is created.

## Run the jobs GitHub queues

`--cloud-github` turns this program into a dispatcher for a repository. It
watches for queued jobs, starts a machine with GitHub's own runner for each
one, and deletes the machine when the job is over. Jobs are triggered by
GitHub as usual, results appear on commits and pull requests, and the
workflow runs with full GitHub Actions compatibility, because GitHub's
runner executes it.

```sh
gotcontext-actions --cloud gcp --cloud-github owner/repo
```

In the workflow, ask for these runners:

```yaml
jobs:
  build:
    runs-on: [self-hosted, gotcontext-actions, gcp]   # or runpod
```

- The command runs until it is interrupted. Keep it running on any computer
  that is always on; it only makes API calls. When nothing is queued, no
  machine exists and nothing is billed.
- It needs `GITHUB_TOKEN`, or a login in the `gh` CLI, with admin access to
  the repository. Each machine gets a runner registration that works for one
  job only.
- `--cloud-max-machines` (default 4) limits how many machines run at once.
  Further jobs wait in GitHub's queue.
- A job gets at most three machine attempts. Restarting the dispatcher
  with the same state preserves that limit. If the job remains queued,
  address the failure and cancel it before submitting a fresh job.
  See [operations and rollback](operations.md).
- Pull requests from forks get no machine, and a runner that GitHub hands
  such a job stops itself before any step runs. `pull_request_target` runs are
  refused the same way when the pull request comes from a fork.

### Run it as a service

On a Linux computer that is always on, a systemd unit keeps the command
running and restarts it after a crash or a reboot:

```ini
# /etc/systemd/system/gotcontext-actions.service
[Unit]
Description=gotcontext-actions cloud runners for owner/repo
After=network-online.target
Wants=network-online.target

[Service]
User=ci
# Holds GITHUB_TOKEN=... and, for runpod, RUNPOD_API_KEY=... ; chmod 600.
EnvironmentFile=/etc/gotcontext-actions.env
ExecStart=/usr/local/bin/gotcontext-actions --cloud gcp --cloud-github owner/repo
Restart=always
RestartSec=10
# Stopping deletes the machines first, which can take a few minutes.
TimeoutStopSec=420

[Install]
WantedBy=multi-user.target
```

```sh
sudo systemctl enable --now gotcontext-actions
```

For `--cloud gcp`, the `ci` user needs the `gcloud` CLI signed in with a
default project. Use one unit per repository and per cloud.

- If the service is killed without time to clean up, for example by a power
  loss, it deletes the machines it left behind when it starts again. It
  keeps a local database under the cache directory for that. One dispatcher
  at a time can open the database for each repository and provider. On upgrade,
  restart first under the original account to import its legacy machine list.
  Keep separate cache homes for separate accounts, especially if using an
  implicit cloud project. If recovery or a database write fails, fix the
  reported problem and restart before resuming new jobs. If it
  never starts again, the provider removes each machine after
  `--cloud-max-duration`.
- Stopping the service while a job runs deletes the job's machine. GitHub
  shows that job as in progress until it notices the runner is gone, or
  until the job's `timeout-minutes`.
- A job that is cancelled before a runner takes it has its machine deleted
  within about 30 seconds. `--cloud-max-duration` still applies to every
  machine.
- Each GitHub job ID can start at most three machines, including retries
  after a dispatcher restart. Registration failures spend no attempts.
  The dispatcher records each attempt immediately before asking the provider
  for a machine, so an interruption then can spend an attempt even if no
  machine starts. Only confirmed job completion clears the record.
- On Linux GCP VMs the runner runs in GitHub's `actions-runner` image with access to
  the VM's Docker, so `container:`, `services:` and `docker` commands work.
  The runner shares the VM's network. Steps outside a job container can
  reach published service ports on `localhost`.
  That image is small: install tools with `setup-*` actions or use
  `container:`. On runpod the runner runs directly in the pod, without
  Docker.
- Jobs of other self-hosted runners, and jobs for GitHub-hosted runners, are
  left alone: a job is taken only if it asks for `gotcontext-actions`.
- GitHub does not charge for self-hosted runner minutes today. It announced a
  $0.002 per minute charge for private repositories and postponed it without
  a new date.

Use a repository you trust the contributors of. Anyone who can start a
workflow there runs code on your cloud machines.

### Windows jobs

On gcp, a job that also asks for `windows` gets a Windows Server 2022 spot VM:

```yaml
jobs:
  test:
    runs-on: [self-hosted, gotcontext-actions, gcp, windows]
```

- The VM is a plain Windows Server Core image. It has PowerShell 5.1, `curl`
  and `tar`, and nothing else: no Git, no Visual Studio, no Docker. Steps
  such as `actions/checkout` and `actions/setup-go` work, because they bring
  what they need. Use `shell: powershell`, there is no `pwsh`.
- It takes about two minutes until the VM answers, against half a minute for
  Linux.
- Google bills the Windows licence per vCPU on top of the spot price. With
  the default `e2-standard-4` that is about $0.24 an hour in all.
- SSH on Windows VMs is a preview feature of Compute Engine.
- Only `--cloud-github` starts Windows machines. `--cloud gcp` from the
  command line and runpod are Linux only.

## Choosing a provider

| | `--cloud gcp` | `--cloud runpod` |
| --- | --- | --- |
| Machine | Compute Engine spot VM | Runpod pod (a container) |
| Docker | Yes: job containers, services, `docker://` steps | No: jobs run directly in the pod |
| Default size | `e2-standard-4`, 50 GB disk | `cpu3g-4`, 40 GB disk |
| GPUs | Not supported yet | `--cloud-machine "NVIDIA GeForce RTX 4090"` |
| Needs | The `gcloud` CLI, signed in, with a default project | `RUNPOD_API_KEY`, or a key saved by `runpodctl config` |
| Can be reclaimed mid-run | Yes, it is a spot VM | No |

Use `gcp` when a workflow needs Docker. Use `runpod` for a fast start or a
GPU. A workflow with `container:`, `services:` or `docker://` steps is
refused on `runpod` before a pod is created. So is a step that uses a
`docker/...` action or runs `docker build`, `docker compose`, `docker run`,
`docker push`, `docker pull` or `docker login`. An action that uses Docker
internally is only found during the run.

On Runpod every `runs-on` label runs in the pod's own image. The default
pins `catthehacker/ubuntu:act-latest` by digest. See `RunPodImage` in
[runpod.go](../internal/cloud/runpod.go) for the exact reference. Override
it with `--cloud-pod-image`. The image needs `bash`, `timeout` and
`/usr/sbin/sshd`.

## Flags

| Flag | Meaning |
| --- | --- |
| `--cloud gcp\|runpod` | Run on a new cloud machine |
| `--cloud-machine` | Machine type. Runpod: `<cpu flavor>-<vCPUs>` or a GPU ID |
| `--cloud-zone` | Zone (gcp) or data center ID (runpod). Repeat to allow several. On gcp the next zone is tried when one has no spot capacity |
| `--cloud-project` | Google Cloud project, when it is not the gcloud default |
| `--cloud-pod-image` | Image for the Runpod pod |
| `--cloud-image` | Linux GCP boot image as `project/family`. Defaults to `cos-cloud/cos-stable`. Use a Container-Optimized OS image with preloaded Docker images for local or dispatched runs. Windows jobs keep their Windows Server image. |
| `--cloud-runner-image` | With `--cloud-github` on GCP, the Docker image of GitHub's runner for Linux jobs. Defaults to the pinned stock image, which has no Python or Node on its path. Name your own image here when jobs expect preinstalled tools. |
| `--cloud-disk` | Disk size in GB |
| `--cloud-max-duration` | Hard limit for the machine's lifetime. Default `1h` |
| `--cloud-runner` | linux/amd64 build of this program to upload |
| `--cloud-github owner/repo` | Serve the jobs GitHub queues for a repository, see above |
| `--cloud-max-machines` | With `--cloud-github`, the most machines at once. Default `4` |
| `--cloud-retries` | Start the workflow again on a new machine this many times when the machine is lost. Default `0` |

On linux/amd64 the running program uploads itself. On other systems the
machine installs the release with the same version, so a build without a
published release needs `--cloud-runner`:

```sh
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o runner-linux ./cmd/gotcontext-actions
gotcontext-actions push --cloud gcp --cloud-runner runner-linux
```

## How the machine is removed

Three separate mechanisms remove the machine, so a failure of one does not
leave it billing.

1. **After the run.** The machine is deleted when the workflow succeeds,
   fails, is cancelled with Ctrl+C, or when creating the machine fails half
   way. Deletion is retried, and the command waits until the provider
   confirms it.
2. **When this computer disappears.** The provider removes the machine after
   `--cloud-max-duration`, without any call from this program. On gcp this
   is the VM's maximum run duration with termination action `DELETE`. On
   Runpod the pod's main process ends after the duration and the pod is set
   to terminate when it exits.
3. **A second limit on Runpod.** The pod also has a stop time ten minutes
   after the duration.

If deletion fails, the dispatcher stops admitting jobs and drains its workers,
even when shutdown is already underway. The command exits with an error that names the machine
and says `MAY STILL BE BILLING`. Machines are named `gca-<random>`; gcp VMs
carry the label `gotcontext-actions=ephemeral`:

```sh
gcloud compute instances list --filter="labels.gotcontext-actions=ephemeral"
```

Nothing persistent is created: no disks that outlive the VM, no volumes, no
firewall rules, no service accounts.

## Caches

What `actions/cache` saves is kept on this computer, so the next machine
restores it. Each project directory has its own store, under `cloud/` in
`--cache-server-path` and apart from the store of local runs. The machine
reaches it through the SSH connection of the run. No bucket, no credentials
on the machine, no cost while nothing runs.

- The content travels over this computer's internet connection. For a large
  cache on a slow line, `--no-cache-server` can be faster.
- A cache saved on gcp is not found on runpod and the other way round when
  the two compress differently, which `actions/cache` treats as two caches.
- With `--cloud-github`, GitHub's own runner uses GitHub's cache service
  instead, as on a GitHub-hosted runner.
- Workflow code on the machine can read and replace what is in the store of
  its project. One run can send at most 20 GB to it, retries included.

## Cost

List prices read from the providers' own price APIs on 2026-12-25
(`us-central1` for Google Cloud). Spot prices change; check before budgeting.

| Machine | Price per hour | Notes |
| --- | --- | --- |
| gcp `e2-standard-2` spot (2 vCPU, 8 GB) | $0.040 | |
| gcp `e2-standard-4` spot (4 vCPU, 16 GB), the default | $0.080 | |
| gcp `c3-standard-4` spot (4 vCPU, 16 GB) | $0.065 | Cheapest per core, newer CPU |
| gcp `n2-standard-4` spot (4 vCPU, 16 GB) | $0.117 | Costs more than E2 on spot |
| gcp extras | $0.0025 external IP, about $0.007 for a 50 GB disk | Charged only while the VM exists |
| runpod `cpu3c-2` (2 vCPU, 4 GB) | $0.06 | On demand |
| runpod `cpu3g-4` (4 vCPU, 16 GB), the default | $0.16 | On demand |
| runpod RTX A5000 (24 GB) | $0.27 secure, $0.16 community | |
| runpod RTX 3090 (24 GB) | $0.50 secure, $0.22 community | |

For comparison, a GitHub-hosted Linux 2-core runner in a private repository
costs $0.006 per minute, which is $0.36 per hour.

- **CPU jobs are cheaper on gcp.** A Runpod CPU pod costs about twice a gcp
  spot VM of the same size, and it has no Docker. Use Runpod for GPUs.
- **Runpod pods here are on demand, not spot.** They are not interrupted.
- **Runpod pods here have no volume.** They use the temporary container disk
  only, so a pod stopped by the second limit bills nothing, and a deleted
  pod leaves nothing behind.
- **Runpod credit is prepaid.** A run fails if the balance reaches zero. No
  data is lost, because nothing is kept on the pod.

## Security

- The connection is SSH with keys made for the run. The machine's host key
  is fixed before it boots, and nothing is uploaded until the machine proves
  it holds that key.
- Secrets, variables and inputs travel in files over that connection, not on
  a command line, and are readable by root only.
- A gcp VM has no service account, so workflow code cannot reach your
  project through the metadata server.
- On Runpod the pod's API key is removed from the environment the workflow
  runs in.
- Only the current run's artifact directory is copied back, and file names
  in it cannot escape the local artifact directory.

Two things to know:

- **Runpod runs steps as root in the pod, without a container around each
  job.** A step can read everything that was uploaded, including secrets the
  workflow did not pass to it. Pass only the secrets the workflow needs. On
  gcp, add `--container-daemon-socket=-` to keep the Docker socket out of
  job containers.
- **gcp needs inbound SSH.** The VM uses the `default` network and its
  public address, so a firewall rule must allow TCP port 22 to it.

## Limits

- A reclaimed spot VM ends the run with an error. With `--cloud-retries`
  the workflow starts again from the beginning on a new machine, so steps
  that already ran, such as a deployment, run a second time. With
  `--cloud-github` a job on a reclaimed VM fails on GitHub; re-run it there.
- Artifacts of more than 20 GB in one run are refused.
- One machine runs the whole workflow. Jobs are not spread over machines.
- The repository is uploaded as files, the same set a local run copies into
  the job container. With `--no-skip-checkout`, `actions/checkout` fetches
  from the remote instead.
- Only `actions/cache` content outlives the machine, see "Caches". Images and
  actions are fetched again on every machine. On gcp that took 6 s for the
  default image and 1 s for three actions.
