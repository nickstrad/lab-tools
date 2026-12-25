# vm-1 disk-growth scenarios

vm-1 is the DigitalOcean droplet where the agents build: a 154 GB root disk
(`/dev/vda1`), Docker 29.7.2 with the containerd image store, and BuildKit.

The guard is `/root/bin/disk-guard.sh`, run every 15 minutes by
`disk-guard.timer`. It reports at 85%. At 93% it runs
`/root/bin/vm-cleanup.sh --apply --include-anon-volumes`, an installed copy of
[`cleanup.sh`](../cleanup.sh).

Sources for this write-up:
- the Docker last-used report, `/root/runs/disk-guard/docker-last-used-report.md` (2026-12-25);
- the guard's history, `/root/runs/disk-guard/last-action.txt` and `disk-guard.log`;
- the kb entry `vm-1-disk-audit-and-safe-cleanup.md` (audit of 2026-11-20);
- the 2026-12-18 cleanup report, `/root/runs/vm1-disk-cleanup-2026-12-17/report.md`;
- the fresh measurements of 2026-12-25 below.

| # | Scenario | Covered by `cleanup.sh`? |
|---|---|---|
| 1 | Go build cache sawtooth | **covered** (Go part) |
| 2 | Docker image ratchet from DSA builds | **covered** (images) |
| 3 | Docker build cache | **covered** (build cache, 96h) |
| 4 | Anonymous volumes from short-lived test containers | **covered** with `--include-anon-volumes` (the guard passes it) |
| 5 | Unreferenced named volumes | **report only** |
| 6 | Go test temp dirs in `/tmp` | write-up only |
| 7 | Review environments and sweep output in `/tmp` | write-up only |
| 8 | Worktree accumulation | write-up only |
| 9 | Other host caches (npm, Go modules, Deno, CLI releases) | write-up only |

## 1. Go build cache sawtooth

- **What grows:** `go build` and `go test` output from every agent's Go work
  (DSA, lab-tools, object-store and others) in the shared `GOCACHE`.
- **Where:** `/root/.cache/go-build`.
- **Rate:** refills to about 3 GB within a day of normal work. It peaked at
  8.5–10 GB before a clean (8.5 GB at the 2026-12-25 15:28 guard clean; 10.2 GB
  on 2026-11-20). After the 18:57 apply it was back to 209 MB within 2 minutes.
- **Evidence:** the guard log's `du -sh /root/.cache/go-build` lines;
  `last-action.txt`.
- **Covered:** yes. The Go part clears it whole after checking for Go's own
  `README` marker.
- **Threshold:** none. It is a pure cache. Clearing it during a build causes
  harmless `unlinkat` races and a recompile.

## 2. Docker image ratchet from DSA builds

- **What grows:** the distributed-systems-algorithms closing passes build
  `dsa-*` images:
  - `dsa-performance`, `dsa-performance-postgres` and `dsa-performance-control`,
    one tag per commit SHA (50 tags on 2026-12-25);
  - `dsa-lessons`, `dsa-property`, and `dsa-formal-lean` / `dsa-formal-tla`.

  Each build adds tags and never removes old ones. Pulled tooling images
  (prometheus, otel collector, curl) also stay after their one-off use.
- **Where:** containerd image store under `/var/lib/containerd`.
- **Rate:** 15.17 GB of images on 2026-12-25, of which 8.3 GB was reclaimable.
  The per-SHA `dsa-performance*` tags are about 1.5 GB each but share layers;
  only about 2 kB of each is unique.
- **Evidence:** `docker-last-used-report.md`. Only `postgres:17`,
  `postgres:17-alpine` and `chrislusf/seaweedfs:4.48` had containers.
- **Covered:** yes. The script removes dangling images, and tagged images with
  no container (running or stopped) whose age is over 7 days. Age counts from
  the newer of Created and LastTagTime.
- **Threshold:** 7 days (`--image-max-age-days`). DSA closing passes rebuild
  within days, and every `dsa-*` image has a Dockerfile in the DSA repo, so
  removing one costs a rebuild, not data.
- **Precious-looking items:** `objstore-dev:local` (1.2 GB, built 2026-11-28)
  and `dsa-formal-lean:4.19.0` (2.1 GB) are slow to rebuild. Both have
  Dockerfiles in their repos, so they count as *rebuildable*; no label needed.
  Both were removed on 2026-12-25.

## 3. Docker build cache

- **What grows:** BuildKit records from the DSA image builds. The largest are
  rust toolchain layers (2.16 GB each), golang base pulls and `go build` steps.
- **Where:** BuildKit state under `/var/lib/docker` and `/var/lib/containerd`.
- **Rate:** 11.6 GB in 73 records on 2026-12-25, none used since 2026-12-21.
  The 2026-11-20 audit found 21.7 GB.
- **Evidence:** `docker buildx du`; `docker system df -v` `LastUsedAt`.
- **Covered:** yes, by `docker builder prune --all --filter until=96h`.
- **Threshold:** 96h, the same window as the 2026-12-18 manual clean. It keeps
  the layers of a build pass that is still in progress. Build cache cannot carry
  a label, so age is the only rule (see [PROTOCOL.md](../PROTOCOL.md)).

## 4. Anonymous volumes from short-lived test containers

- **What grows:** containers started with `--rm` that declare a `VOLUME`
  (the Postgres test signature) leave an anonymous volume of 40–43 MB each.
- **Where:** `/var/lib/docker/volumes/<64-hex>`.
- **Rate:** 29 volumes were created on 2026-12-25 alone, about 1.2 GB a day on
  busy days.
- **Evidence:** `docker-last-used-report.md` (volumes section). The guard removed
  2 of them on 2026-12-25 at 15:28.
- **Covered:** yes, with `--include-anon-volumes`, which the guard passes. The
  script removes 64-hex volumes that no container mounts, are unlabeled and are
  older than 12 hours. That is the guard's pre-existing rule, approved by Nick
  on 2026-11-27.
- **Threshold:** 12h (`--volume-min-age-hours`). A test run's volumes are long
  orphaned by then.

## 5. Unreferenced named volumes

- **What grows:** named volumes left behind by compose projects and
  dev-container caches.
- **Where:** `/var/lib/docker/volumes/<name>`.
- **Rate:** slow. 13 named unreferenced volumes, 2.4 GB, on 2026-12-25.
- **Covered:** report only. The dry-run lists them every time; `--include-volumes`
  would remove them, but the owner has not ruled that for vm-1.
- **Precious-looking items (unlabeled, 2026-12-25):**
  - *Make rebuildable / allow pruning (recommended):* `mansio-nm-*`
    (5 × 176 MB of `node_modules`), `mansio-deno-dir` (229 MB),
    `objstore-gocache` (330 MB), `objstore-gomod` and `project-skeleton-gomod`.
    These are dependency caches that refill from source. Ask the owner to allow
    `--include-volumes` for them, or have their compose files mark them as
    caches.
  - *Label it or make it reproducible (owner's call):*
    - `litefleet-seedcache` (558 MB, created 2026-10-21) and
      `sqlite-internals_lab-work` (450 MB) hold generated data. Without a seed
      script they would be slow to regenerate.
    - `trinkets-redis_redis-data` and `trinkets-valkey_valkey-data` are tiny
      but hold state.
  - *Long-lived stacks:* the volumes of the running `tsdb-*` (up 2 months),
    `sqlite-internals-seaweedfs-1`, `flamethrower-*` and `astra-*` stacks are
    safe while their containers exist. If the data must survive `compose down`,
    add `cleanup.keep: "true"` to the service or volume in their compose files.
  - The stopped `portfolio-e2e-db` container (`postgres:17-alpine`, last used
    2026-09-21) protects its image and volume by reference. Ownership is still
    unconfirmed (kb audit).

## 6. Go test temp dirs in `/tmp`

- **What grows:** `go test` and `go build` work dirs (`/tmp/go-build*`),
  `t.TempDir()` leftovers (`/tmp/Test*`) and `csvassert-*` dirs left by killed or
  timed-out runs.
- **Rate:** 0.6–1.9 GB a day (the 2026-12-18 report). On 2026-12-25 there were
  24 `go-build*` dirs (1.1 GB), 6 `Test*` dirs and 1 `csvassert-*` dir.
- **Covered:** write-up only. A safe rule needs per-path checks: not modified
  for 48h, not a git checkout, and not any process's cwd, open file, argument or
  environment. The 2026-12-18 manual clean used exactly that rule, removing
  11.5 GB. It is the next extension candidate for `cleanup.sh`.

## 7. Review environments and sweep output in `/tmp`

- **What grows:** gateway review environments (`/tmp/zgw-*`: 55 dirs, 5.7 GB),
  gate-sweep output (`/tmp/gate.SfaMe8`: 5.2 GB) and per-review scratch
  (`/tmp/c30-pins-review`: 1.3 GB). `/tmp` was 23 GB in total on 2026-12-25.
- **Covered:** write-up only. This is evidence that someone may still want.
  systemd-tmpfiles ages `/tmp` at 30 days, so the November entries clear
  themselves around 2026-12-25 to 2026-12-31. Shortening that to 14 days is an
  owner decision.

## 8. Worktree accumulation

- **What grows:** agent worktrees, each with its own dependency directories.
- **Where and rate (2026-12-25):**
  - `cache-dividend-videos-work`: 7.6 GB.
  - `distributed-systems-algorithms-work`: 3.6 GB, with 97 worktrees registered
    on the DSA repo (185 on 2026-12-18).
  - `resume-framework-work`: 1.2 GB.
  - On 2026-11-20, `c4video-work` was 42.7 GB.
- **Covered:** write-up only, never automatic. Worktrees can be dirty or hold
  unmerged branches; the kb audit found 12 dirty and 4 unmerged. Consolidation
  needs a per-worktree review.

## 9. Other host caches

- **What grows:**
  - npm `~/.npm/_cacache` (2–7 GB);
  - the Go module cache `/root/.local/share/go/pkg/mod` (2–4 GB);
  - Deno `~/.cache/deno` (2–3 GB);
  - old Codex CLI releases in `~/.codex` (about 480 MB each);
  - HuggingFace and Playwright caches.
- **Covered:** write-up only. All are rebuildable; the kb recipe lists the
  commands. They fit the script's shape (pure caches) and are candidates for
  extension. The Go module cache needs care: it is shared with running test
  chains, and `go clean -modcache` forces re-downloads.

## Run history

| When (UTC) | Who / mode | df before → after | Reclaimed by category |
|---|---|---|---|
| 2026-11-20 | Astra, manual safe pass (kb recipe) | 87% → 61% | about 40 GB: Go, npm, Docker build cache, Deno, apt |
| 2026-12-18 05:xx | Opus, manual category (a) | 89% → 80% | 11.5 GB of `/tmp` Go test dirs, 4.1 GB of build cache over 96h |
| 2026-12-25 15:28 | guard (old inline clean) | 93% → 88% | Go build cache 8.5 GB, 2 stale anonymous volumes |
| 2026-12-25 18:57 | `cleanup.sh --apply --include-anon-volumes`, supervised | 91% → 79% (139 → 122 GB used) | Go build cache 2.9 GB, 60 images 6.9 GB, build cache 9.0 GB (`builder prune` reported 11.16 GB), 4 anonymous volumes 167 MB; total 18.9 GB |
