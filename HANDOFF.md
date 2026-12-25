# Agent handoff — gotcontext-actions

Written **2026-12-25**. If `git log -1` differs from the commits below, re-verify before trusting anything here.

## Objective

GitHub Actions runner derived from nektos/act (`github.com/oimiragieo/gotcontext-actions`) that runs workflows on the local machine, or on a cloud machine that is created for one run and deleted after it.

## Repository and branch

- Path: `C:\dev\projects\gotcontext-actions`
- Remote: `https://github.com/oimiragieo/gotcontext-actions.git`
- Branch: `main`. Pull request #23 (ephemeral cloud runners, upstream merge) is merged as `9e4fd87`. Later changes go to `main` in small commits, validated locally.

## Commits on the branch

| Commit | What |
| --- | --- |
| `e4f978e` | Merge upstream nektos/act `9ae6f10` (80 commits, security fixes), Go 1.26.12, upstream-only automation removed |
| `13af385` | `--cloud gcp\|runpod`, git executable bit kept on upload, version-notice request removed |
| `8b1545b` | Cloud hardening from the commit security review, remaining lint findings cleared |
| `54db597` | A missing `gcloud` CLI is reported before anything is recorded for teardown |
| docs commit | This file, backlog, README, `docs/cloud.md`, CLAUDE.md |

## What was verified, and how

| Claim | How |
| --- | --- |
| `--cloud gcp` runs a workflow end to end | Live, twice. Spot `e2-standard-4` in `us-central1-a`: service container (redis answered `+PONG`), masked secret, `upload-artifact` then `download-artifact` in a second job, artifact copied back. About 1 min 40 s wall time, of which about 37 s until the VM accepted SSH. |
| `--cloud runpod` runs a workflow end to end | Live, twice. `cpu3g-4` pod: `actions/checkout`, `actions/setup-node`, masked secret, artifact copied back. About 1 min 45 s, 35 s until ready. |
| The machine is deleted after the run | After each run `gcloud compute instances list` showed no `gca-*` VM and `GET /v2/pods` returned an empty list. |
| The provider removes the machine when the client dies | Both clients killed with `Stop-Process -Force` while the job ran, limit 3 minutes. The GCP VM went `STOPPING` and disappeared and the pod disappeared, both about 3 minutes after creation, with no client alive. |
| `--container-daemon-socket=-` reaches the machine | Remote log line: `daemon socket '-'`. |
| The Runpod API key is not visible to the workflow | A step printed the names in `/proc/1/environ`: only `PATH`. |
| A GCP VM has no service account | Metadata server returned an empty account list in the probe. |
| Lint | `golangci-lint` v2.11.4 in a Linux container on a clean clone of `54db597`: `0 issues.` |
| Merge gate | `CGO_ENABLED=1 go test -race -count=1 -timeout 180s ./internal/common/ ./internal/model/ ./internal/cloud/` in a Linux container on `54db597`: all three `ok`. |
| Vulnerabilities | `govulncheck ./...` on go1.26.12 at `54db597`: `No vulnerabilities found.` |
| Refusals cost nothing | No release to install, no `gcloud`, a Docker job on Runpod and `--watch` each failed with a clear error and no machine was created. |
| Short suite | `go test -short ./...` in a Linux container on `8b1545b`: all 16 packages `ok`. Not repeated for `54db597`, which only adds a check in `internal/cloud/gcp.go`. |

## Remote CI

All 16 checks on pull request #23 pass at `177296d` (2026-12-25), including the four Linux test shards, lint and snapshot, which were red on `main` before this branch. Fixed on the way: stale `pkg/` paths in the fixture build, codespell, Dependabot and gitleaks configuration; a local action read before checkout that kept a wrong fallback; a read-only helper file that failed the second run in the same directory; a fixture that assumed the upstream owner.

## GitHub dispatcher (`--cloud-github`)

Verified live on 2026-12-25 against this repository with a throwaway branch: a push queued the jobs, the dispatcher started one machine per job with GitHub's own runner, the jobs passed on GitHub, and every machine and runner registration was gone afterwards.

| Case | Result |
| --- | --- |
| gcp job with a service container and `docker run` | passed; push to green in 96 s |
| gcp job with `container:` | passed |
| runpod job with `actions/setup-node` | passed |
| runner that cannot start (missing library, first attempt) | three attempts, each pod deleted, then given up |
| dispatcher killed while a runner name is registered | next start hit a name conflict; names are now unique |
| job-started hook that refuses fork pull requests | ran on gcp and runpod for a push and allowed it; fork, deleted-fork, broken and missing events refused in a container test of the same script. No real fork pull request was opened. |

Two mistakes found by live runs after `43d70b6`, both fixed in the next commit: registering runners without the `self-hosted` label left every job queued (GitHub does not add it for these registrations), and the first hook picked the runner's `node24_alpine` build, which cannot run, so it refused every job. Between `43d70b6` and that commit, `main` could not serve jobs.

`bd1254b` makes the hook kill the runner on a refusal or on its own error, so that a step with `if: always()` cannot run. A push-triggered run with a build of `bd1254b` passed on gcp and runpod, and GitHub-hosted CI passed on that commit.

The systemd unit from `docs/cloud.md` was run in WSL (as `gotcontext-actions-test`, with `--cloud runpod`) at `3c94baa`: it started, served a queued job, and `systemctl stop` during the job deleted the pod in 4 seconds with result `success`. During that test the WSL instance was shut down once without warning, most likely by WSL's idle timeout. The service came back on its own, but the pod of its first life stayed until I deleted it by hand; only the provider limit would have removed it.

Release rehearsal at `214ee28`, nothing published: a GoReleaser snapshot in a container built the archives for all platforms, and the real `install.sh` (with only the download host and the tag lookup pointed at a local server) installed `gotcontext-actions_Linux_x86_64.tar.gz`, verified its checksum and ran the binary. Do not use `git push --tags`; see backlog C1. The binary still prints `act version` for `--version`.

When testing live from Git Bash, stop the dispatcher with `taskkill //F //PID "$(cat /proc/$!/winpid)"`. `kill` does not reach the Windows process, and a leftover dispatcher serves the next test's jobs.

Not run live: a job cancelled while its machine boots (unit tested), more queued jobs than `--cloud-max-machines`, private repositories.

## Not verified

- **Install from a release.** On Windows and macOS the cloud machine installs the release that matches the client's version. No release exists, so that path has never run. All live runs used `--cloud-runner` with a cross-compiled binary from a Windows client.
- **A Linux client uploading itself.** Covered by unit tests through the same code path as `--cloud-runner`, not run live.
- **A real spot reclaim.** Simulated only, by dropping the connection in a unit test.
- **GPU pods on Runpod.** The request body is unit tested; no GPU pod was created.
- **Full `go test ./...`** with Docker and live clones.

## Known limits

See backlog C1–C7. The ones a user meets first: no release to install from (C1), no retry after a spot reclaim (C3), every cloud run starts with cold caches (C5).

## Cloud accounts used

- The owner's default gcloud project. Probe and test VMs only, all deleted. No other VM in the project was touched.
- The owner's Runpod account. Three CPU pods, all terminated.
- Cost: a few cents in total.

## Decisions and constraints

- GCP goes through the `gcloud` CLI and Runpod through its REST API, so no cloud SDK was added to `go.mod`. `golang.org/x/crypto` moved from indirect to direct for SSH.
- SSH keys made per run are ECDSA P-384; the key exchange uses the ML-KEM hybrid when the server offers it.
- One machine per workflow run, not per job.
- Merge gate stays short: race tests for `common`, `model`, `cloud`. Not full `go test ./...`.
- No force-push; do not touch other agents' worktrees.

## Next steps (ordered)

1. Read remote CI on the pull request for this branch (backlog C2).
2. Owner: cut a release so `--cloud` works without `--cloud-runner` off Linux (C1), then run one cloud job from Windows without the flag.
3. Close Dependabot #21/#22 as stale once the branch lands; take #19/#20 one at a time.
4. C3 spot retry and C5 persistent caches are the next product steps.

## Hard rules

- Credit nektos/act; no fake 100% GHA parity (`PARITY.md`).
- Never leave a cloud machine running after a test. Check both providers before ending a session.
- Compose skills via skill-library-map; do not paste skill lists into CLAUDE.md.
