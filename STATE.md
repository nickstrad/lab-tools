# Home Lab Platform — current mission state


> **Twin update 2026-12-01 19:05 CT - publication block CLEARED.** Nick completed
> gh auth login on the lab (account nickstrad, repo+workflow scopes, git
> protocol configured by gh). Twin pushed local main: origin/main is now
> 0a454f7, verified equal to local HEAD. The publication-blocked note below
> is superseded. Stage 2 still waits only on Nick running
> sudo /home/nick/Software/lab-tools/infra/k3s/install.sh.

Updated 2026-12-02 UTC. Full brief and design doc read before work:
`/home/nick/briefs/home-lab-platform-brief-2026-12-01.md` and
`/home/nick/briefs/home-lab-platform-doc-2026-12-01.txt`.

## Result and blockers

- **Stage 1 implemented, independently reviewed and merged locally into main.**
  Pinned k3s/containerd install + verify; user-local Helm bootstrap;
  persistent Prometheus values/deploy/verify; private access and recovery runbook.
- **Stage 2 stopped before changes at the required sudo boundary.** Exact
  pending command for Nick, in a new pane of tmux `lab-platform-orch`:
  `sudo /home/nick/Software/lab-tools/infra/k3s/install.sh`.
  The script exited 3; no password was read/stored, no prompt is held open.
  No live cluster, node/pod Ready, query JSON, runtime image digests or restart
  proof exists. Reboot was neither authorized nor performed.
- **Stage 3 detailed plan written.** Object Store and Mini Gateway inspected
  read-only; no project changes or campaigns. See links below.
- **Publication blocked by Git write authentication.** HTTPS push failed:
  `fatal: could not read Username for 'https://github.com': No such device or address`.
  Connected GitHub get_repo reported user push/admin permission, but create_tree
  returned HTTP 403 `Resource not accessible by integration`; no remote write
  occurred. Do not mistake local main for published origin/main.
- Nick's additional Muse request is merged: origin/docs/muse-ssh-kb `3f1f8b4`,
  conflict-free merge `f900bae`, verified by a fresh Sol agent. It adds kb/
  and SSH-access documentation only; no SSH configuration was changed.

## Artifacts and recommendations

- [Shared plan](docs/home-lab-platform-plan.md): campaign specs, durable results,
  outcomes/replay/cancel, artifact retention, telemetry, resource admission,
  sequencing and design Phases 2–5 acceptance.
- [Object Store plan](docs/object-store-platform-plan.md): source
  `f83b36810e34f1b7086549e0e58b78602ba7a6dd`. Reuse full-store Go simulation
  and Rapid/fuzz tests; objsim CLI is toy-only currently. Add images/probes,
  solve cached UDP peer-address refresh, and distinguish three-node baseline
  from nine-node routed migration tests. Independent immutable-object canary;
  do not treat objload exit 0 as sufficient workload/correctness acceptance.
  Nick owns subsequent Object Store landing.
- [Mini Gateway plan](docs/mini-gateway-platform-plan.md): source
  `f97d830eaead71fd8547d24e7cadfcac2eaf31c1`. Reuse tier S native sweeps and
  explicitly scoped CSV assertions; preserve fixed-seed property limitations.
  Add images/drain-aware readiness and external dependency mode for Docker-based
  tier R. PG17 retained PVC, safe Secret/config handling, static fleet budget
  including rollout/cancel connections, independent SQL canary.
- [Runbook](runbooks/home-lab-platform.md): exact install/verification/private UI
  commands, disk/retention limits, service restart and non-destructive recovery.
- [Stage 1 review](docs/evidence/stage1-review.md),
  [host inventory](docs/evidence/host-inventory-2026-12-01.txt),
  [Stage 2 output](docs/evidence/stage2-attempt.txt),
  [Muse merge](docs/evidence/muse-merge.md).

Recommendation: finish privileged bootstrap; implement the minimal native
campaign/evidence path; complete shared OTel/alert delivery; deploy one app at
a time; collect actual seven-day baselines before scoped faults. One background
shard initially, max 2 CPU/2 GiB; selected app stack max 2 CPU/3 GiB; monitoring
max 2 CPU/2 GiB; preserve OS/control-plane and recovery headroom. Storage budget
includes both app datasets, two independent canary ledgers and results. Local
PVC sizes are not hard filesystem quotas. No HA or rollback-safety claim.

## Validation and versions

Implementation `3744f82`, review fixes `a7a9f4f`, review record `a67f196`.
ShellCheck 0.11.0, Bash parsing, pinned Helm download/chart rendering, manifest
privacy/resource checks, refusal paths and whitespace checks passed. Root
repeated shell checks and checked documentation links. This is static/render
validation, not runtime success. Existing Go modules were unchanged.

Pins: k3s v1.37.2+k3s1, Helm v3.22.1 (`v3.22.1+gd6c1a0e` installed user-locally),
Prometheus community chart 31.0.1 / app v3.16.0. Initial Prometheus is self-scrape
only at 15 seconds, 30-day/10-GB TSDB block retention, 15Gi retained local PVC.
OTel, host/pod metrics, alerts and notification delivery are explicitly future
work. API/kubelet use tailnet 100.70.66.48; UI uses localhost forwarding.

Host: Ubuntu 26.04.1 x86_64, Ryzen 7640HS, 6 physical/12 logical CPUs,
about 12 GiB RAM, initially 83 GiB free on 98 GiB root. Final read-only check:
k3s inactive; SSH/Tailscale active; Docker/host-containerd/Postgres inactive,
matching their pre-task state. No existing volume or administrative network
configuration changed. Host Postgres 18 remains untouched.

## Resume and publication

Canonical checkout: `/home/nick/Software/lab-tools`, main. Working/review branch:
`home-lab-platform` at `/home/nick/Software/lab-tools-platform`. Preserve it as
review/history evidence. Origin/main initially aec82e4; merged local installer
07d3577 rather than overwriting newer bu-cloud/pplx/Go-guide work. The earlier
publication state and mission checkpoints are retained under docs/evidence/.

After configuring Git authentication locally, fetch/recheck origin/main and
push the combined reviewed main (never force-push):

```sh
cd /home/nick/Software/lab-tools
git fetch origin
git log --oneline --left-right main...origin/main
git push origin main
```

Resolve/review any newly arrived remote work before pushing if it diverged.
After Nick runs the pending sudo install:

```sh
cd /home/nick/Software/lab-tools
./infra/k3s/verify.sh
./infra/install-helm.sh
./platform/prometheus/deploy.sh
./platform/prometheus/verify.sh
```

Then, only while safe on the newly installed platform, run
`sudo systemctl restart k3s` and repeat both verification scripts plus
`systemctl is-active ssh tailscaled`. Record actual outputs/image IDs, update
this state/runbook and push. No reboot. No destructive uninstall or PVC removal.
The application plans do not authorize application code changes in this mission.

Knowledge updated in repo kb/ and `/home/nick/AI/data/home-lab-platform.md`;
local kb entry indexed and search/open verified. No credentials in Git.

## Final review checkpoint

Fresh cross-plan review PASS recorded in
[docs/evidence/plan-review.md](docs/evidence/plan-review.md), commit 026f26a.
Source-derived commands, readiness/fleet caveats, memory/CPU and 55 GiB storage
budget reconciled. Both application checkouts remain clean. All merged histories
(07d3577, aec82e4 and 3f1f8b4) are ancestors of the combined branch.
