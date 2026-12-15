# Threat model

This is the threat model for the Tailpipe Azure plugin (`tailpipe-plugin-azure`). It names what the plugin protects, who can reach it from outside, and each boundary with the control that holds it. Keep it in step with the code: a change that adds or moves a boundary updates this file in the same pull request.

Status is written as it stands on `develop`. A control that is proposed but not merged says so, and a boundary with no control yet is listed under [Known gaps](#known-gaps), never described as protected.

## What the plugin is

A plugin that the `tailpipe` host runs as a local process. It reads Azure data and hands rows to the host. It has two sources and two tables:

- `azure_blob_storage` downloads log and cost files from a storage container to a temp folder, and `azure_activity_log_api` reads the Activity Log from Azure Monitor.
- `azure_activity_log` and `azure_cost_and_usage_actual` turn those records into rows.

It runs with the privileges of the user who runs `tailpipe collect`. It does not listen on a port.

## Assets

| Asset | Where it lives | Why it matters |
|---|---|---|
| Azure credentials | The connection config (`client_secret`, `certificate_path`, `certificate_password`, `username`, `password`) and the `AZURE_*` variables it falls back to | Anyone holding them acts as that identity in the user's tenant |
| The user's `az login` | The Azure CLI's own token cache, used when no credential is configured | A sign-in with whatever rights the user has |
| Collected log and cost data | The temp folder while a blob download runs, then the host's own store | Activity Log and cost records name people, resources and spend |
| The release workflow secrets | `RELEASE_APP_PRIVATE_KEY`, `SHIPYARD_SLACK_BOT_TOKEN`, `SHIPYARD_ORG_TOKEN` and `WEB_BUILDS_APP_PRIVATE_KEY` passed to the central release workflow | They let the central release flow act as the hub's release App and as Shipyard's Slack bot and org token, so a leak lets someone publish as the release process |
| The published plugin | The GitHub Release and the GHCR image | Users run it with their own credentials, so a tampered build runs as them |

## Who can reach the plugin from outside

- **Anyone who can write to a storage container being collected.** They control every blob name and every byte of every file the blob source reads. The plugin does not choose what is in the container.
- **Azure API responses.** The Activity Log API, the identity endpoints and the blob service answer over TLS to a client that the Azure SDK builds. A response is trusted as coming from Azure and is not trusted as well formed.
- **A person who can change the environment or the folder the user runs `tailpipe` from.** `PATH`, `AzureCLIPath` and the working folder reach the `az` subprocess.
- **A contributor with a pull request, or anyone who can comment on one.** The test workflows run with a read-only token and no secret. The Shipyard workflows run in the base repo's context on `pull_request_target` and on a `/` comment; see boundary 6.

The connection config is written by the user and is trusted. It is not an outside input, but its secrets must not leave the process.

## Boundaries and controls

### 1. Connection config to credential

`config/azure_connection.go` picks one credential type from each config field, falling back to its own `AZURE_*` variable (`AZURE_TENANT_ID`, `AZURE_SUBSCRIPTION_ID`, `AZURE_CLIENT_ID`, `AZURE_CLIENT_SECRET` and the like), and builds it with `azidentity`: client secret, certificate, username and password, managed identity, or the Azure CLI as the fallback.

- **Control:** the secrets go straight into `azidentity` and are not written to a log, an error or a row: the plugin logs the account name and container only, and an error names the credential type and wraps the SDK's error.
- **Control:** `Validate` rejects an unknown `environment`, a certificate path with no password and a username with no password.
- **Reviewer check:** a new log line, error or row field that can carry a config value is a break of this boundary.

### 2. The `az` subprocess

With no credential configured the plugin runs `az account show -o json` to learn the subscription (`getSubscriptionIDFromCLINew`).

- **Control:** the arguments are fixed. Nothing from a blob, a response or a config value goes into them. On Linux and macOS the command runs with no shell; on Windows it runs through `cmd.exe /c az`, again with fixed arguments.
- **Control (proposed, not yet on `develop`):** a fixed working folder and a PATH with no empty entry, so the lookup cannot run a program from the folder `tailpipe` was started in. Issue #164 tracks it and PR #166 carries it. Until that merges, the PATH the lookup builds can still hold an empty entry.
- **Control (proposed, same PR):** a timeout, so a hung `az` cannot hold the collection.
- **Known limit:** on Linux and macOS the plugin finds `az` by name on its own process's `PATH`, and `AzureCLIPath` only goes at the front of the PATH the `az` script then uses to find its helpers. On Windows `cmd.exe /c az` looks in its current folder before `PATH`. Whoever controls those inputs controls which program runs.

### 3. Blob names to local paths

`DownloadArtifact` in `sources/blob_storage` writes each blob to `TempDir/<blob name>`.

- **Control:** the temp folder is created per collection by the SDK and removed when the source closes. The SDK walks the container and downloads a blob only when its name satisfies the partition's file layout.
- **Known limit:** the plugin joins the name onto the folder with `path.Join` and does not itself check that the result is still inside it. See [Known gaps](#known-gaps).

### 4. Activity Log API responses

`sources/activity_log_api` lists events from Azure Monitor with a filter built from the collection's time range.

- **Control:** the filter holds only formatted timestamps from the host, never text from a response or the config. The range is limited to the 90 days the API allows.
- **Control:** the subscription ID comes from the credential's config or `az`, and the client is built by `armmonitor` with the cloud chosen by `environment`.
- **Known limit:** the loop reads `ID` and `EventTimestamp` of each event without a nil check, as the API always sets them.

### 5. The table mappers

`tables/activity_log` and `tables/cost_and_usage_actual` parse records that came from a container or an API: JSON for the Activity Log files, CSV and JSON `tags` for cost files.

- **Control:** parsing uses `encoding/json` and `encoding/csv`, never `eval`, a template or a shell. A value is copied into a typed row field and never used as a path, a command or a query.
- **Known limit:** the Activity Log file mapper dereferences `resourceId` without checking that it is present. A record missing it can panic the mapper. See [Known gaps](#known-gaps).

### 6. The release workflows and their secrets

- **Control:** `shipyard-release.yml` and `shipyard-pr.yml` are copies kept identical across repos and call the central `turbot/shipyard-workflows`. They start with `permissions: {}` and each job names what it needs. The four secrets are passed only to the release router, and GitHub withholds secrets from a `pull_request` run opened from a fork. The router acts on pushes, tags, pull requests, reviews and manual dispatch; pushes and dispatches by a bot are refused unless it is one of three named release identities.
- **Control:** a hub plugin holds no signing key. The release gate, tag and GitHub Release run centrally, as the hub's release App.
- **Control:** `registry-publish.yml` passes no secret, uses only the job's own `GITHUB_TOKEN` with `packages: write`, and pins the shared workflow to a commit. `test-pr.yml` and `test-candidate.yml` build and test with `contents: read` and no secret, and `test-candidate.yml` publishes nothing.
- **Control:** third-party actions in the test workflows are pinned to a commit. `go.mod` pins the Go toolchain and `.github/scripts/check-release-build.sh` fails the pull request and release-candidate builds made with another version, with cgo on or not static; the published build is made by the central workflow.
- **`shipyard-pr.yml`** runs on `pull_request_target`, `issue_comment` (only a comment that starts with `/`, on a pull request) and manual dispatch. It runs in the base repo's context with `pull-requests`, `issues`, `statuses`, `actions` and `id-token` write and `contents: read`, and it passes no secret. Whether it ever runs a fork's code is decided in the central `pr.yml`; this repo's copy only calls it.
- **Control:** `stale.yml` and `sync-labels.yml` call `turbot/steampipe-workflows` with a token whose scopes the workflow names, and no secret.
- **Known limit:** `shipyard-release.yml` and `shipyard-pr.yml` use `turbot/shipyard-workflows@v0`, and `stale.yml` and `sync-labels.yml` use `steampipe-workflows@main`. Both are moving refs that their owner can change, so trust in them rests on those repos.

## Known gaps

These have no control today. Each is a candidate for its own issue from the security audit (#163); remove a line here when its fix merges.

- **Blob name escaping the temp folder.** `path.Join` resolves `..`, so a blob name that does is written outside the temp folder when the layout lets it through. It needs a check that the cleaned path is under `TempDir`.
- **A record missing `resourceId`.** The Activity Log file mapper dereferences it, so one malformed record can panic the plugin. It needs a nil check and an error for that row.
- **The `az` lookup** until PR #166 merges (boundary 2).

## Keeping this current

When a change adds an outside input, a subprocess, a file write, a network call, a secret or a workflow, it updates the matching boundary above, or adds one. The security audit re-checks this file against the code and records what changed since the last audit.
