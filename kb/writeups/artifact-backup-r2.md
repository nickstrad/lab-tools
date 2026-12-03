# Artifact backups on nickstradlab

The CLI source and install steps live at
`~/Software/lab-tools/artifact-backup/README.md`. The
`artifact-backup-env` wrapper loads private configuration and launches the
binary or rclone with that environment. Keep the configured bucket private.
A bucket-scoped R2 Object Read & Write token is sufficient. Leave the
Cloudflare client IP filters blank if this host's public egress IP can
change.

## Nickstradlab status

The CLI, loader and rclone are installed in `~/.local/bin`. The loader
uses `~/.config/artifact-backup/backup.env`. The configured source repos
are `nickstrad/object-store` and `nickstrad/mini-gateway`. The destination
is `labbackup:lab-artifacts/artifacts/v1`. Live verification on 2026-12-03
uploaded a smoke file, skipped its duplicate, restored identical bytes and
confirmed Prometheus received both run samples. GitHub discovery succeeded
with zero published release assets. The systemd service passed with the
Infisical machine identity. The daily user timer is enabled for 03:30 UTC
with up to 15 minutes of jitter, and user lingering is enabled.

## Setup and schedule

Install rclone on the Linux box and follow the CLI README. Open
`~/.config/artifact-backup/backup.env` locally and enter the repo list and R2
endpoint. Put the following names in Infisical `prod:/shared`.

- `RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID` for the R2 S3 Access Key ID.
- `RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY` for the R2 S3 Secret Access Key.
- `BACKUP_GITHUB_TOKEN` for a GitHub Contents read token if the repos are private.

`CLOUDFLARE_R2_API_TOKEN` is the existing account API credential.
Use `lab-secrets names` to check the names without displaying values.

```sh
cd ~/Software/lab-tools
lab-secrets run -- ~/.local/bin/artifact-backup-env rclone lsf labbackup:lab-artifacts
lab-secrets run -- ~/.local/bin/artifact-backup-env ~/.local/bin/artifact-backup sync
```

Use the real bucket name in the listing command. Publish one small Release
asset first. Confirm the CLI reports it uploaded, rerun to see it skipped,
and restore it before enabling a timer.

```sh
install -d ~/.config/systemd/user
install -m 644 artifact-backup/systemd/artifact-backup.{service,timer} ~/.config/systemd/user/
systemctl --user daemon-reload
systemctl --user enable --now artifact-backup.timer
systemctl --user list-timers artifact-backup.timer
journalctl --user -u artifact-backup.service
```

The user timer needs lingering if backups should run while logged out.
Configure Infisical Universal Auth for `lab-secrets` before enabling
unattended runs. See `~/Software/lab-tools/secrets/README.md` or
`~/AI/data/infisical-secrets.md` for the lab's machine identity setup.
Update `WorkingDirectory` in the unit if the checkout moves. To add another
repo, append its `owner/repo` to `BACKUP_REPOSITORIES` and grant the GitHub
token access if required. The timer uses the same CLI command as a manual
run.

## Grafana

Use the existing OTLP HTTP receiver. On the k3s host, get the collector
Service IP and set the full metrics URL in the local config. If the Service
is recreated, check its IP again.

```sh
K3S_CONFIG_FILE=/dev/null KUBECONFIG="$HOME/.kube/lab-platform.yaml" \
  k3s kubectl -n observability get svc otel-collector
# In backup.env, replace CLUSTER_IP with that address.
# BACKUP_OTLP_METRICS_URL='http://CLUSTER_IP:4318/v1/metrics'
```

For a temporary local test, port-forward `svc/otel-collector` from port 4318
and set the URL to `http://127.0.0.1:4318/v1/metrics`. To provision the
dashboard on a lab with the existing observability stack:

```sh
platform/observability/apply.sh grafana
```

Open **Lab → Artifact Backups**. The dashboard shows the time, duration and
outcome of the last run, plus historical uploads, skips, verified downloads
and failures by stage. `Loaded` counts a verified downloaded asset even if
its R2 upload fails. `Store failed` includes the remote presence check and
upload. GitHub discovery, download and source validation failures count under
`GitHub failed`. A failed write reports a failed run even if other assets
were saved. Metrics use stable job/command/stage labels, and rapid manual
runs can share a chart interval. The charts show the highest count per
interval so a quick retry cannot hide a prior upload or failure. Zoom the
time range or inspect the journal for individual timestamps and errors.
Failures before the wrapper launches the CLI appear in the journal.

## Restore or migrate

```sh
# From the repo root, replace the prefix with BACKUP_DESTINATION.
lab-secrets run -- ~/.local/bin/artifact-backup-env rclone copy labbackup:lab-artifacts/artifacts/v1 ./restore
# For an image bundle, extract it into an empty directory and run from there.
sha256sum -c SHA256SUMS
gunzip -c image.tar.gz | sudo k3s ctr images import -
```

Read `build.txt` for the imported tag and source commit. Deploy that local
tag with `IfNotPresent` during an offline restore and smoke-test it. The
registry digest is useful to track the published image. The saved archive
carries the local tag used for import. To migrate storage, create a second
rclone remote, copy the entire prefix to it, verify with `rclone check`
(using `--download` if the two backends expose different hashes), then
switch `BACKUP_DESTINATION` in the config.
