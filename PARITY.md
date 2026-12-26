# GitHub Actions parity notes for gotcontext-actions

Act aims for local fidelity with GitHub Actions, but **is not 100% compatible**.

Official upstream gap list (also see https://nektosact.com/not_supported.html):

## Locally implemented / improved in this tree

| Feature | Status |
| --- | --- |
| Matrix `fail-fast` | Cancels sibling cells on failure. Unrelated jobs can finish. |
| Matrix expansion | Up to 256 combinations after exclusions and includes. The limit applies before CLI filtering. A fully excluded matrix is skipped. |
| `--validate --strict` | Checks required workflow fields and dependency graphs before starting execution services |
| `--watch -C dir` | Polls the selected project, reloads workflows and run inputs, and assigns a fresh default run ID to each run |
| `--action-offline-mode` | Requires cached actions and reusable workflows. A cache miss fails without a remote checkout. Disables forced image pulls. |
| Job `timeout-minutes` | Enforced |
| Job `continue-on-error` | Enforced |
| Local action `pre:` | Runs (parity with remote actions) |
| `GITHUB_TOKEN` env | Injected when a token is configured |
| Workflow `run-name` | Interpolated and logged |
| `concurrency` (one invocation) | Case-insensitive groups. `queue: single` replaces pending work and `queue: max` allows 100 waiting entries in order. Nested wait cycles return an error. |
| `permissions` | Parsed and logged (advisory only; PAT scopes ≠ GITHUB_TOKEN) |
| Step summaries | Collected and printed at job end |
| Artifact server | Starts by default under cache home (`--no-artifact-server` to disable) |
| `--strict-platforms` | Fail instead of skipping unmapped `runs-on` |
| `--oidc-mock` | Local JWT endpoint for `ACTIONS_ID_TOKEN_REQUEST_URL` |
| `--env-secret-file name=path` | Optional deployment-environment secrets |
| `--env-var-file name=path` | Optional deployment-environment vars |
| `--step-summary-file path` | Publish aggregated step summaries once per plan in workflow, stage, job and matrix order |
| `--cloud gcp\|runpod` | Runs the workflow on a machine created for the run and deleted after it ([docs/cloud.md](docs/cloud.md)) |
| Concurrency scalar YAML | `concurrency: group-name` and `queue` field parsed |

## Event selection

`gotcontext-actions push --eventpath event.json --list` uses the same
event filters as execution. For a push, the runner checks `ref` against
branch or tag rules. Tag pushes skip path filtering. Pull requests use
the base branch. An explicit `types` filter checks the payload action.
The `-j` flag requests a job directly.

Local path matching uses the union of added, removed and modified paths
from the supplied commits. A locally computed union can include a file
whose changes were later reverted. When the available payload cannot
decide a filter, the runner keeps the workflow eligible. This includes
pull requests without file lists and incomplete push histories. No GitHub
API lookup is made to fill these gaps.

`--watch` polls file metadata every two seconds. It ignores Git metadata,
the project's top-level `.gitignore` patterns, and configured runner output
paths. Keep other generated files outside the watched tree or ignore them.
A write that preserves file size, mode and modification time can go unnoticed.

## Cannot fully clone (GitHub cloud-only)

| Feature | Why |
| --- | --- |
| Real OIDC / cloud role assumption | Only GitHub can mint tokens trusted by AWS/GCP/Azure |
| Environment protection rules / reviewers | Requires GitHub API and human approvals |
| True `GITHUB_TOKEN` permission scopes | Hosted runners mint a job-scoped App token |
| Windows / macOS hosted VM fidelity | act uses Linux containers or host execution |
| Cross-run artifact download by run id | Local server is scoped to the current act process |

## Guidance

- Prefer documenting gaps over claiming full parity.
- Use `--oidc-mock` only for local smoke tests of OIDC *clients*; use long-lived cloud credentials for real deploys under act.
- Prefer `catthehacker/ubuntu:act-*` images for broader action compatibility than micro Node slim tags.
