# CLAUDE.md

Guidance for agents working in this repository.

## Skill routing

Before inventing process or loading many skills: read **`C:\Users\oimir\.cursor\skills\skill-library-map\SKILL.md`** (and its `manifest.json`). Load 1–3 leaves from that map. Do not paste the full skill list here — it drifts.

Session state for the next agent: [HANDOFF.md](HANDOFF.md), [backlog.md](backlog.md), [README.md](README.md) “What a new session should trust”, `.orchestrator/state.json`.

## Project Overview

**gotcontext-actions** — GitHub Actions runner for a local machine or an ephemeral cloud machine (`--cloud gcp|runpod`, see [docs/cloud.md](docs/cloud.md)). Derived from [nektos/act](https://github.com/nektos/act) (MIT; see NOTICE). Module: `github.com/oimiragieo/gotcontext-actions`. Go **1.26+** (see `go.mod`). Compatibility is intentionally incomplete — [PARITY.md](PARITY.md).

## Common Commands

- `make build` — binary to `dist/local/act`
- `make test` / `make lint-go` / `make format` / `make tidy` / `make pr`
- **Merge gate (preferred):** `CGO_ENABLED=1 go test -race -count=1 -timeout 180s ./internal/common/ ./internal/model/ ./internal/cloud/`
- `go run golang.org/x/vuln/cmd/govulncheck@latest ./...` — require a real “0 affecting” line; exit 0 alone is not enough
- Full `go test ./...` is heavy (Docker/live clones); not the merge gate

## Architecture

Layout: thin `cmd/*` → `internal/cli` → `internal/runner` → adapters (`container`, `artifacts`, `oidc`, …). `internal/cli` → `internal/cloud` for `--cloud`: it uploads the repo and a linux/amd64 build of this program to a new machine and runs the normal CLI there. Expressions: `internal/expr`. Domain: `internal/model`, `internal/common`.

Fitness: golangci **depguard** (adapters must not import `runner`/`cli`). No `go-arch-lint` gate.

Executor pattern: `internal/common` `Executor` = `func(ctx context.Context) error` with `.Then` / pipelines / parallel / `.If`.

## Linting

`.golangci.yml`: stdlib `errors`, `logrus` as `log`, testify (not gotest.tools), complexity ≤20, importas aliases.

## Testing

testify; fixtures under `internal/runner/testdata/` (vendored action `node_modules` are fixtures, not Go deps).

## Session lessons (2026-10)

- Stale Dependabot after layout moves → tip `go get`, then close the bot PR.
- Race needs per-step `CGO_ENABLED=1` when workflow sets global `0`.
- `moby/go-archive` v0.3+: use `compression.None`, not `archive.Uncompressed`.
- “govulncheck clean” expires when the Go patch line moves — re-run on tip before claiming.

## Cloud runs (2026-12)

- `--cloud-github owner/repo` (`internal/cloud/github.go`) polls a repository's queued jobs and starts one machine per job with GitHub's own runner. It reuses `cloud.Run` through `Options.Script`; keep it that way so teardown stays in one place.
- Runner registrations must list `self-hosted` themselves, and the job-started hook must use `externals/node[0-9][0-9]`, not the `_alpine` builds. Both were broken once and only a live run showed it.
- Every new CLI flag needs an entry in `cloudFlags` (`internal/cli/cloud.go`): forwarded, handled, or left out to be refused. `TestCloudFlagsExist` checks the table against the real flags.
- Teardown is registered before the create call and ignores cancellation. Do not call the provider before that `defer` in `cloud.Run`.
- The provider-side limit is the backstop for a dead client: GCP `--max-run-duration` + `DELETE`, Runpod `timeout` on the pod's main process + `terminateOnExit`. Keep both when touching `gcp.go` / `runpod.go`.
- Container-Optimized OS mounts `/home`, `/var` and `/tmp` noexec; the run directory is under `/var/lib/google`. cloud-init `ssh_keys` does not set the host key there, the startup script does.
- Runpod: REST API v2 at `https://api.runpod.io/v2` (v1 is gone). Pods are containers without Docker, so jobs run with `-self-hosted`.
- `actions/cache` content of a CLI cloud run is stored on the client: `Options.Cache` starts the cache server locally and `remote.cache` forwards a port of the machine to it, on `Endpoint.Bridge` where there is one (gcp: Docker's bridge address, opened by the startup script) so `container:` jobs reach it. Keep it optional; a refused forward only warns.
- Windows machines (`Machine.Windows`, gcp, `--cloud-github` only) run PowerShell that arrives on standard input. The startup script stops sshd before it writes the host key: sshd reads the key per connection, and a restart afterwards cut off the first session without an error, in two of four live runs.
- The Windows job-started hook needs `$ErrorActionPreference = 'Stop'`; without it a missing event file let the job through.
- Live cloud tests cost money and are not in CI. Unit tests use an in-process SSH server (`internal/cloud/cloud_test.go`) and skip on Windows.

