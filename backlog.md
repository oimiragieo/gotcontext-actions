# Backlog — gotcontext-actions

Honest state + receipts. Newest update: **2026-12-25**, branch `feat/cloud-ephemeral-runners` (local only, not pushed). Tip: `git log -1`.

## Open

| ID | Item | State | Note |
| --- | --- | --- | --- |
| C1 | Publish a release from this repository | **OPEN — owner action** | No release exists. Until one does, `--cloud` on Windows/macOS needs `--cloud-runner`. On 2026-12-25 at `214ee28` a GoReleaser snapshot built all archives and `install.sh` installed from them over a local web server (checksum verified, binary ran), so the remaining unknown is only the real GitHub download. Push one tag by name (`git push origin v0.1.0`): the local clone holds 99 upstream `v0.2.x` tags, the remote holds none, and `git push --tags` would start `release.yml` for every one of them. |
| C3 | Retry a workflow when a spot VM is reclaimed | **NOT STARTED** | Today the run ends with an error and the VM is deleted. |
| C4 | GPU machines on `--cloud gcp` | **NOT STARTED** | The VM image is Container-Optimized OS without GPU drivers. GPUs work on `--cloud runpod`. |
| C5 | Caches that outlive the machine | **NOT STARTED** | Every cloud run starts cold: images, action cache and `actions/cache` content are lost with the machine. |
| C6 | One machine per job for `--cloud` runs started from the command line | **NOT STARTED** | `--cloud-github` already uses one machine per job. |
| C8 | Run the `--cloud-github` dispatcher as a service | **NOT STARTED** | The systemd unit in `docs/cloud.md` was run in WSL on 2026-12-25. Open: after a hard kill the restarted command does not delete the machines of its previous life (the provider limit does), and it loses its per-job machine counts. |
| C7 | Size cap when fetching artifacts from the machine | **NOT STARTED** | A hostile workflow with root on the machine can send an unbounded stream. Paths are confined; size is not. |
| B6 | Dependabot [#19](https://github.com/oimiragieo/gotcontext-actions/pull/19)/[#20](https://github.com/oimiragieo/gotcontext-actions/pull/20) gomod groups, [#21](https://github.com/oimiragieo/gotcontext-actions/pull/21)/[#22](https://github.com/oimiragieo/gotcontext-actions/pull/22) otel | **OPEN** | This branch already moves otel to v1.48.0 and the Go line to 1.26.12, so #21/#22 should close as stale once it lands. Group PRs: one at a time. |
| B8 | Host-mode speed path | **NOT STARTED** | Competitor gap only. |
| B9 | Service-container health checks | **NOT STARTED** | Same. |
| B10 | Pre-push local runner UX | **NOT STARTED** | Same. |
| B11 | `TestGetSocketAndHostNoHostNoSocketDefaultLocation` Windows slash flake | **OPEN** | Not a product bug. |
| B12 | `TestGitCloneExecutor` needs the network | **OPEN** | Timed out at 200 s under `-race` in a container on 2026-12-25. Not the merge gate. |

## Done on this branch (2026-12-25)

| ID | Item | Receipt |
| --- | --- | --- |
| C8a | `--cloud-github`: serve the jobs GitHub queues with GitHub's own runner on one machine per job | Live on gcp and runpod, see HANDOFF.md. |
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
