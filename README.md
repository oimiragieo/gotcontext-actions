# gotcontext-actions

A GitHub Actions runner for your own computer, or for a cloud machine that exists only for one run.

**Derived from [nektos/act](https://github.com/nektos/act)** (MIT). See [NOTICE](NOTICE) and [LICENSE](LICENSE). Upstream project: [nektos/act](https://github.com/nektos/act). This is not an official nektos product.

Compatibility with GitHub Actions is intentionally incomplete; see [PARITY.md](PARITY.md). Layout notes are in [docs/architecture/README.md](docs/architecture/README.md).

## Run in the cloud

```sh
gotcontext-actions push --cloud gcp      # spot VM with Docker
gotcontext-actions push --cloud runpod   # pod, CPU or GPU, no Docker inside
gotcontext-actions --cloud gcp --cloud-github owner/repo   # run the jobs GitHub queues
```

The machine is created for the run and deleted after it, whether the workflow passes, fails or is cancelled. The provider also removes it after `--cloud-max-duration` (default one hour) if this computer goes away. Setup, flags, security notes and limits are in [docs/cloud.md](docs/cloud.md).

## What a new session should trust

Local merge gate: `CGO_ENABLED=1 go test -race -count=1 -timeout 180s ./internal/common/ ./internal/model/ ./internal/cloud/`. Full `go test ./...` (Docker plus live clones) is not the merge gate.

Receipts for the current branch are in [HANDOFF.md](HANDOFF.md); open work is in [backlog.md](backlog.md).

| Result | Evidence |
| --- | --- |
| Worked | `--cloud gcp` and `--cloud runpod`, run live on 2026-12-25: workflow with a service container, a secret and an artifact on gcp; `actions/setup-node` and an artifact on Runpod. Both machines were gone afterwards. |
| Worked | Client killed mid-run on both providers with a 3 minute limit: each provider removed its machine without the client. |
| Worked | Upstream nektos/act `9ae6f10` merged. Go 1.26.12. `govulncheck ./...`: `No vulnerabilities found.` |
| Worked | `golangci-lint` v2.11.4 on a clean Linux clone: `0 issues`. |
| Do not treat as proven | Remote CI. The branch is not pushed, so no GitHub-hosted run has seen it. |
| Do not treat as proven | Installing the runner from a release on the cloud machine. No release exists yet, so only `--cloud-runner` and the linux/amd64 self-upload path are exercised. |
| Do not "fix" as product bugs | `TestGetSocketAndHostNoHostNoSocketDefaultLocation` can fail on Windows path slash style. `TestGitCloneExecutor` needs the network and can time out. |

Binaries: `cmd/gotcontext-actions` and `cmd/act` call `internal/cli`.

## Overview

> "Think globally, run locally"

Run your [GitHub Actions](https://developer.github.com/actions/) locally! Why would you want to do this? Two reasons:

- **Fast Feedback** - Rather than having to commit/push every time you want to test out the changes you are making to your `.github/workflows/` files (or for any changes to embedded GitHub actions), you can use `act` to run the actions locally. The [environment variables](https://help.github.com/en/actions/configuring-and-managing-workflows/using-environment-variables#default-environment-variables) and [filesystem](https://help.github.com/en/actions/reference/virtual-environments-for-github-hosted-runners#filesystems-on-github-hosted-runners) are all configured to match what GitHub provides.
- **Local Task Runner** - I love [make](<https://en.wikipedia.org/wiki/Make_(software)>). However, I also hate repeating myself. With `act`, you can use the GitHub Actions defined in your `.github/workflows/` to replace your `Makefile`!

> [!TIP]
> **Now Manage and Run Act Directly From VS Code!**<br/>
> Check out the [GitHub Local Actions](https://sanjulaganepola.github.io/github-local-actions-docs/) Visual Studio Code extension which allows you to leverage the power of `act` to run and test workflows locally without leaving your editor.

# How Does It Work?

When you run `act` it reads in your GitHub Actions from `.github/workflows/` and determines the set of actions that need to be run. It uses the Docker API to either pull or build the necessary images, as defined in your workflow files and finally determines the execution path based on the dependencies that were defined. Once it has the execution path, it then uses the Docker API to run containers for each action based on the images prepared earlier. The [environment variables](https://help.github.com/en/actions/configuring-and-managing-workflows/using-environment-variables#default-environment-variables) and [filesystem](https://docs.github.com/en/actions/using-github-hosted-runners/about-github-hosted-runners#file-systems) are all configured to match what GitHub provides.

Let's see it in action with a [sample repo](https://github.com/cplee/github-actions-demo)!

![Demo](docs/img/act-quickstart.gif)

# Act User Guide

Please look at the [act user guide](https://nektosact.com) for more documentation.

Compatibility with GitHub Actions is intentionally incomplete; see [PARITY.md](PARITY.md) for what works, what is mocked, and what cannot be cloned locally.

# Support

Need help? Ask in [discussions](https://github.com/oimiragieo/gotcontext-actions/discussions)!

# Contributing

Want to contribute to act? Awesome! Check out the [contributing guidelines](CONTRIBUTING.md) to get involved.

## Manually building from source

- Install Go tools 1.26+ - (<https://golang.org/doc/install>)
- Clone this repo `git clone https://github.com/oimiragieo/gotcontext-actions.git`
- Run unit tests with `make test`
- Build and install: `make install`
