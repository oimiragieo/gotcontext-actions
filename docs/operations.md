# Operating gotcontext-actions

## Before an upgrade

- Record the running version, binary location, service user, cache home,
  repository, provider and project. Retain the previous verified archive
  and its configuration. Keep credentials out of the incident record.
- Build with at least the Go version in [go.mod](../go.mod). CI reads
  that file. Use a supported toolchain per the
  [Go release policy](https://go.dev/doc/devel/release#policy).
  Run the [local merge gate](../README.md#what-a-new-session-should-trust)
  with CGO and a C compiler. Docker integration needs a separate test host.
- For releases built with the SPDX workflow, verify the selected archive,
  its matching `<archive>.spdx.json` file and `checksums.txt` against the
  expected repository, release workflow and tag. For each file
  run the following [GitHub CLI check](https://cli.github.com/manual/gh_attestation_verify)
  with `FILE` and `TAG` set. Compare both file hashes against the verified
  checksum file. Stop on any mismatch or missing attestation.

```sh
gh attestation verify "$FILE" --repo oimiragieo/gotcontext-actions \
  --signer-workflow oimiragieo/gotcontext-actions/.github/workflows/release.yml \
  --source-ref "refs/tags/$TAG"
```

A binary attestation covers the released file. Record external runner and
job image references separately. For reproducible deployments, choose
reviewed [image digests](https://docs.docker.com/dhi/explore/security-concepts/digests/)
where the image selector accepts them. Locally selected job images can
still use mutable tags.

For the GCP GitHub dispatcher, update `RunnerImage` in
`internal/cloud/github.go` with each [runner release](https://github.com/actions/runner/releases).
Check the versioned tag with `docker buildx imagetools inspect`, confirm the
Linux amd64 manifest and record the index digest. Retain the version before
the digest for operators. Run `TestDispatcherImage` and the queue tests,
then verify one ephemeral job before rolling it out. The recorded digest
identifies the initial container image. GitHub's runner can update itself
after startup.

For Runpod, inspect `catthehacker/ubuntu:act-latest` with the same command.
Test the candidate digest with `--cloud-pod-image` on one CPU pod, verify
artifact retrieval and confirm deletion in the provider inventory. Update
`RunPodImage` in `internal/cloud/runpod.go` and run `TestRunPodImage`.
The CLI also accepts explicit custom images.

When updating MegaLinter, check the Go flavor action's `runs.image` at the
new workflow commit and match `make lint-rest` to that image.

## Rehearse a release locally

Use an isolated checkout with an empty `dist` directory. Install the
GoReleaser version in [release.yml](../.github/workflows/release.yml)
and the Syft version in [install-syft.sh](../.github/ci/install-syft.sh).
With Bash, jq and GNU coreutils available, run the following commands.

```sh
go mod tidy -diff
goreleaser check
SYFT_CHECK_FOR_APP_UPDATE=false goreleaser release --snapshot
bash .github/ci/verify-release.sh
```

Inspect the selected archive for licenses, NOTICE and
[upstream provenance](provenance.md). Compare the extracted executable's
`go version -m` output with the accompanying inventory. A snapshot stays
local. Attestation and publication require the release workflow.

## Drain and recover a dispatcher

1. Pause new workflow submissions. Let jobs finish before stopping
   the [service](cloud.md). Stopping it early tears down active machines.
   Keep the documented stop timeout and check the service result and logs.
2. Investigate `teardown_failed`, state errors or a nonzero stop immediately.
   Match logged machine names to the original provider account and project.
   Confirm removal with the provider, including every attempted GCP zone
   or every Runpod results page. Record time, job ID, machine, outcome and
   operator. Escalate unresolved billing to the provider.
3. Preserve the stopped service's dispatcher database and any legacy
   machine list together under `gotcontext-actions/cloud` in the cache home
   (`XDG_CACHE_HOME` or `~/.cache`). Never edit or restore a live database. Restart
   with the same cache home and project to retry tracked cleanup. If the
   cache was lost, reconcile the provider inventory and queued jobs before
   restarting. Machine attempt counts cannot be recovered from an empty cache.
4. With debug logging, inspect `cloud_queue` for persistent partial scans,
   growing queue age or stalled activity. Compare `cloud_machine_start`
   and `cloud_machine_finish` by job ID, machine and attempt. A finished
   machine alone does not establish the GitHub job conclusion.

## Rollback and acceptance

Stop admissions and repeat the drain checks. Restore the previous verified
binary and matching configuration. A version predating the dispatcher
database cannot read its recovery records or budgets. Reconcile outstanding
machines and cancel exhausted queued jobs before that downgrade. Retain the
database for recovery. Do not replay an older snapshot over newer attempts.

Check the selected binary's version, list a known local workflow and run
a disposable local job. For a direct cloud canary, set `--cloud-retries 0` and
check the downloaded artifact contents. For a dispatcher canary, set
`--cloud-max-machines 1` and check the GitHub job conclusion. In both
cases use a short explicit lifetime and verify that no canary machines
or registrations remain before restoring admissions.
Record actual recovery time and lost work against the deployment owner's
recovery targets. Historical test timings are not service commitments.
