# Home Lab Platform mission state

Source: `/home/nick/briefs/home-lab-platform-brief-2026-12-01.md` and
`/home/nick/briefs/home-lab-platform-doc-2026-12-01.txt`, both read in full.
Order: Stage 1 scripts/review/land/push, Stage 2 installation, Stage 3 cross-repo plan.

## Checkpoint: inventory and reconciliation

- Host: nickstradlab, nick, tmux session `lab-platform-orch`.
- Ubuntu 26.04.1 LTS, x86_64, kernel 7.0.0-44-generic.
- Ryzen 5 7640HS: 6 physical cores, 12 logical CPUs. RAM about 12 GiB,
  11 GiB available; swap 4 GiB unused. Root 98 GiB, 11 GiB used, 83 GiB available.
- Docker, host containerd and Postgres intentionally inactive; SSH and Tailscale active.
  No k3s, kubectl, Helm or shellcheck initially on PATH.
- LAN 192.168.1.245; tailnet 100.70.66.48; public IPv6 exists, so binding
  private endpoints explicitly matters. Existing routes: LAN 192.168.1.0/24,
  Docker 172.17.0.0/16. No observed overlap with 10.42/16 or 10.43/16.
- Origin/main fetched at aec82e4; dependency installer 07d3577 was NOT pushed.
  Worktree `/home/nick/Software/lab-tools-platform`, branch `home-lab-platform`,
  starts at origin/main and merges the installer branch, preserving both histories.
  Previous bu-cloud/pplx state retained in docs/evidence/prior-state-2026-12-01.md.
- Scripts delegated to fresh builder; independent review required before landing.
- Packaging: small shell interface, upstream pinned Prometheus Helm chart/values;
  no operator/Grafana/GitOps. Personal application packaging remains Stage 3 plan only.

## Pending

Stage 1 implementation, validation and independent review; Stage 2 sudo-aware
install and real verification; Stage 3 repository inventory and detailed plan.
No privileged installation attempted and no cluster state changed at this checkpoint.
Sudo requires Nick's interactive password: never guess/store/bypass it. If blocked,
record exact resume command here and proceed with Stage 3 per brief.

## Checkpoint: Stage 1 implementation and review underway (2026-12-02 UTC)

Scripts now exist in infra/ and platform/prometheus/. Selected pins verified
against upstream: k3s v1.37.2+k3s1, Helm v3.22.1, Prometheus chart 31.0.1
(app v3.16.0). Downloads use pinned SHA256 hashes. Prometheus uses a retained
local PVC, 30-day/10GB TSDB retention, and private access. Shared OTel and
notifications remain later plan work. Independent reviewer is checking final
rendering and safety before landing. Actual inventory is in
`docs/evidence/host-inventory-2026-12-01.txt`. No privileged changes yet.

## Checkpoint: Stage 1 review PASS

Implementation commits 3744f82 and a7a9f4f passed independent review; report
`docs/evidence/stage1-review.md` committed a67f196. Root repeated shellcheck,
Bash parsing and full diff whitespace checks. Helm chart rendering/checksum,
resource/private-service assertions, refusal paths and upstream pins checked.
This is not live-cluster proof. Landing to main and pushing before Stage 2.

## Checkpoint: Stage 2 blocked by sudo; publication authentication pending

Stage 1 merged into local main at 9885e6f. `git push origin main` failed:
`fatal: could not read Username for 'https://github.com': No such device or address`.
No local Git credential helper/gh found; checking the connected GitHub tool.

Actual invocation `/home/nick/Software/lab-tools/infra/k3s/install.sh` exited 3:
```text
SUDO REQUIRED; no changes made. Nick must run in his terminal:
  sudo /home/nick/Software/lab-tools/infra/k3s/install.sh
```
This is the exact pending privileged command. Nick can run it in a new pane of
`lab-platform-orch`; automation is not holding a password prompt. No k3s service,
cluster, Prometheus deployment, query proof or restart check exists yet.
Helm v3.22.1 was installed user-locally for rendering without sudo.
Continuing Stage 3 read-only repository inventory and planning per the brief.
