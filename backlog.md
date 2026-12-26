# Backlog — gotcontext-actions

Reviewed **2026-12-26**. Check `git log -1` and the [handoff](HANDOFF.md) for the scope of historical results.

## Status

| ID | Item | State | Note |
| --- | --- | --- | --- |
| C4 | GPU machines on `--cloud gcp` | **NOT STARTED** | The VM image is Container-Optimized OS without GPU drivers. GPUs work on `--cloud runpod`. |
| C6 | One machine per job for `--cloud` runs started from the command line | **NOT STARTED** | `--cloud-github` already uses one machine per job. |
| C8 | Per-job budgets after dispatcher restart | **IMPLEMENTED** | `TestRegistrationFailuresDoNotSpendMachineBudget` checks a restart with persisted state. Live recovery of budgets remains unverified. |
| B8 | Host-mode speed path | **NOT STARTED** | Competitor gap only. |
| B9 | Service-container health checks | **PARTIAL** | `RunContext.waitForServiceContainers` already polls Docker health. The runner has a MySQL health-check fixture. Specify remaining parity cases before adding another wait path. |
| B10 | Pre-push local runner UX | **NOT STARTED** | Same. |
| B11 | `TestGetSocketAndHostNoHostNoSocketDefaultLocation` on Windows | **DONE** 2026-12-26 | The test expected the raw Windows path; the code returns forward slashes. Passes on Windows now. |
| B12 | Network-dependent Git clone fixtures | **DONE** | `TestGitCloneExecutor`, `TestCloneIfRequired` and action cache tests use local Git repositories. Other integration tests can still require a network. |

## Verification follow-up

The watch implementation no longer depends on `go-fswatch`. Refresh the
dependency audit for this module graph before release. The historical
results below apply only to their recorded revisions.

## Historical results (2026-12-25)

| ID | Item | Receipt |
| --- | --- | --- |
| C8a | `--cloud-github`: serve the jobs GitHub queues with GitHub's own runner on one machine per job | Live on gcp and runpod, see HANDOFF.md. |
| C3 | `--cloud-retries`: start again on a new machine when one is lost | Unit test with a dropped connection. No real spot reclaim seen. |
| C7 | Artifacts over 20 GB per run are refused, and a refused archive closes the connection | Unit test. |
| C8a | The dispatcher deletes machines a hard kill left behind when it starts again | Live on gcp 2026-12-25: VM survived `taskkill /F`, restart deleted it. Unit test on the fake machine. |
| B6 | Dependabot queue emptied | #24 (Go modules) merged as `60d2665`; #25 (Actions versions) merged through #26 as `b40fadf` with the secret-scanner allowlist for one test fixture; #20 closed as superseded. |
| C1 | Release published, install from it verified | `v0.1.0` published 2026-12-25 from `c72f3e0` (release run 51877511898, 12 archives, provenance attested). The released Windows binary, checksum and attestation verified, ran a workflow with `--cloud gcp` and no `--cloud-runner`: the VM installed the release, the job passed, the VM was deleted after 39 s. Tag one version by name; never `git push --tags`, the clone holds old upstream tags. |
| C5a | `actions/cache` content outlives the machine | Live 2026-12-25 on gcp and runpod: one machine saved 20 MB, a new machine restored it. The store is this computer's, reached through the SSH connection. Unit test with a forwarded port. |
| C5b | Cold start measured, action downloads fixed | Measured 2026-12-25 with checkout, setup-node and cache on the released `v0.2.0`: cloning two actions with their history took 56 s of a 107 s gcp run; the image pull took 6 s. Cloud runs now default to `--use-new-action-cache`, which fetches one commit: the job ends after 45 s on gcp and 20 s on runpod. Caching images was not worth building. `v0.2.0` published, installed and its cache verified on both. |
| C5c | A job with `container:` reaches the cache on gcp | Live 2026-12-25: a plain job and a `container:` job each restored on a second machine. sshd forwards the port on Docker's bridge address, which other machines cannot reach. Runpod has no containers. No unit test for the choice of address. |
| C1b | `v0.3.0` published and verified | 2026-12-25 from `249955c`, release run 51892444556. The released Windows binary ran on gcp and runpod: a plain and a `container:` job each restored their cache on a second machine, no action clones, job done after 48 s on gcp and 21 s on runpod. |
| C9 | Windows jobs with `--cloud-github` on gcp | Live 2026-12-26: a job with checkout, setup-go and `go vet` passed on a Windows Server 2022 spot VM, three runs in a row, VM deleted each time. The hook was run locally against eight events. Not covered: a real fork pull request, Windows from the command line, tools beyond what actions install. |
| C0 | `--cloud gcp` and `--cloud runpod`: create, run, fetch artifacts, delete | Live runs on both providers, see `docs/cloud.md` and HANDOFF.md. |
| B1/B2 | Go 1.26.12, `x/net` v0.65.0, `x/crypto` v0.62.0, otel v1.48.0 | `govulncheck ./...` → `No vulnerabilities found.` on go1.26.12. |
| B3 | Lint debt | `golangci-lint` v2.11.4 on a clean Linux clone of `54db597`: `0 issues.` |
| B4 | Snapshot/Chocolatey failure | Chocolatey and winget publishing were removed with the upstream merge; GoReleaser builds `gotcontext-actions` archives only. |
| B16 | Fixture `node_modules` Dependabot noise | Upstream deleted the vendored fixtures; the merge took the deletion. |
| — | Merge upstream nektos/act `9ae6f10` (80 commits) | `e4f978e`. `UPSTREAM_PIN.txt` still names the original fork point. |
| — | Removed the version-notice request to `api.nektosact.com` | It reported OS, architecture and version to upstream's server on every run. |

## Earlier waves

- #10 CGO race step · #11 go-git 5.19.2 · #13 crypto 0.57 + Go 1.26.8 · #15 go-archive 0.3.0 + `compression.None` · #16/#17 README queue.
- B13 race CI step green (PR #10 run `37774733432`) · B15 `.go-arch-lint.yml` deleted, depguard only.
