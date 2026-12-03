# Artifact backup

`artifact-backup` copies published GitHub Release assets and individual local
files to a named rclone object-store destination. Cloudflare R2 is the Linux
lab default. Use GHCR for Kubernetes image pulls if desired. Files intended
for backup must be published as Release assets or passed to `backup`.

## Install and configure

Requires Go 1.26 to build, rclone at runtime, and Bash with GNU stat for the
Linux loader. From the root of this repo:

```sh
install -d -m 700 ~/.config/artifact-backup
install -d ~/.local/bin
(cd artifact-backup && go build -o ~/.local/bin/artifact-backup ./cmd/artifact-backup)
install -m 755 artifact-backup/scripts/load-config.sh ~/.local/bin/artifact-backup-env
# Run once to create the config, then edit it.
install -m 600 artifact-backup/config/backup.env.example ~/.config/artifact-backup/backup.env
```

Set `BACKUP_REPOSITORIES` to the GitHub owners and repos you want to poll.
For private repositories put `BACKUP_GITHUB_TOKEN` in the lab secret store.
Use a fine-grained token with Contents read access to those repositories.
Public repositories work without a token, subject to GitHub's anonymous limits.

Create an R2 bucket, give its token Object Read & Write access to that bucket
and copy the S3 API endpoint into the config. In Infisical `prod:/shared`,
store the S3 Access Key ID as `RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID`
and the S3 Secret Access Key as `RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY`.
`lab-secrets run --` injects the pair into the loader's environment.
The existing `CLOUDFLARE_R2_API_TOKEN` is for the Cloudflare API.

For a separate lab that uses a local file, set
`ARTIFACT_BACKUP_SECRET_SOURCE=file`. The optional mode defaults to
`.secrets/cloudflare_r2.txt` under the working directory. The
[credential example](config/cloudflare_r2.txt.example) shows the two
literal assignments it accepts. Use mode 600 and run from the repo root,
or set `ARTIFACT_BACKUP_R2_SECRETS` to an absolute path.
See the [Linux setup and restore runbook](../kb/writeups/artifact-backup-r2.md)
for Infisical, timers and Grafana.

## Commands

```sh
lab-secrets run -- ~/.local/bin/artifact-backup-env ~/.local/bin/artifact-backup sync
lab-secrets run -- ~/.local/bin/artifact-backup-env ~/.local/bin/artifact-backup sync -repos owner/one,owner/two
lab-secrets run -- ~/.local/bin/artifact-backup-env ~/.local/bin/artifact-backup backup ./run-logs.tar.gz
```

`sync` paginates published releases, including prereleases, and their uploaded
assets. It addresses objects by `github/owner/repo/release-id/asset-id/name`.
An existing object of the expected size is skipped. A conflicting size is
reported and left untouched. A new asset is staged in `BACKUP_TMPDIR` or the OS
temp directory, verified against GitHub's published size and SHA-256 when
available, and copied with rclone's immutable and checksum options. A
same-sized remote object is trusted on the normal polling path. For a full
integrity check, restore the bundle and check its checksums. Older GitHub
assets without a published SHA-256 receive a size check during ingestion.

`backup` stages a finalized local file under `local/sha256/filename`. Pack
directories as archives first. The largest downloading or uploading item must
fit in the staging directory. Run one scheduled writer per destination.
Keys use released asset IDs or a local content hash, so a retry after an
interrupted upload can skip completed objects.

Successful and skipped items are JSON lines on stdout with `key`, optional
`tag`, and `status`. An empty run produces zero lines. The JSON log on
stderr includes a run ID and counters. Exit 0 means success or help,
2 means command syntax error, and 1 means a run or configured telemetry
delivery failed. A partial run preserves completed uploads and reports a
nonzero exit. Rerun the same command to retry. Provider errors report operation
and status while omitting credentials, remote response bodies and signed URLs.

## Producing backups in other repositories

Copy one of the workflows under
[templates/github-actions](templates/github-actions) to the target repo's
`.github/workflows/`. Set the Dockerfile/build context or Go entry point and
adjust the tag pattern if needed. The image workflow builds for Linux amd64
by default, pushes a versioned image to GHCR, and publishes a Docker image
archive and build metadata as a Release asset. The Go example publishes a
binary and checksums. Both publish unique asset names per workflow attempt.
For an immutable release, publish all bundles together with the initial
`gh release create`. A published immutable release requires a new tag for
additional builds. If one repo uses both templates with immutable releases,
combine their build outputs in a single release publication job.
Add manifests, API specifications, fixtures or a second runner image as
needed. GitHub release assets must each be smaller than 2 GiB. If a bundle
exceeds that, publish separately restorable parts or use the local `backup`
command for the larger file. GitHub Actions artifact uploads and packages
that never become Release assets lie outside the poller's input.

## Implementation and tests

`internal/domain` validates repositories and artifact identity.
`internal/backup` owns transfer ordering, staging, validation, retry
eligibility and run accounting through source and store interfaces.
`internal/github`, `internal/objectstore`, and `internal/otlp` implement
external I/O. The CLI logs and formats results. rclone isolates storage
configuration from the Go binary and supports signed, multipart uploads.
To migrate, copy the old prefix with rclone, then change the named remote or
destination. Keep the same layout to preserve skip behavior.

Run the offline checks from this directory:

```sh
go test ./...
go test -race ./...
go vet ./...
go test ./internal/domain -run '^$' -fuzz '^FuzzAssetKey$' -fuzztime 5s
go test ./internal/backup -run '^$' -fuzz '^FuzzVerificationAndRepeat$' -fuzztime 5s
```
