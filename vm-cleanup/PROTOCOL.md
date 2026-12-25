# Docker protection protocol: the `cleanup.keep=true` label

This is the canonical statement. Other docs (lab-tools `AGENTS.md`, `README.md`,
the repo kb, and vm-1's global agent files) give a short version and point here.
[`cleanup.sh`](cleanup.sh) implements it; if this text and the script ever
disagree, the script's behavior is what happens, so fix whichever is wrong.

## The rule

On a lab VM, `cleanup.sh` prunes Docker from evidence: build cache unused for
more than 96 hours, dangling images, and images that no container references and
that are older than 7 days. The guard on vm-1 runs it automatically when the root
disk reaches 93%.

**Anything that must not be deleted carries the label `cleanup.keep=true`, set
when it is created.** Anything without the label is fair game under the script's
normal rules. Protection is opt-in and visible: `docker inspect` shows the label.
The script has no name list.

## How to apply it

| Resource | CLI | Compose |
|---|---|---|
| Image | `docker build --label cleanup.keep=true -t name:tag .` or `LABEL cleanup.keep=true` in the Dockerfile | `build: { labels: { cleanup.keep: "true" } }` |
| Volume | `docker volume create --label cleanup.keep=true name` | `volumes: { name: { labels: { cleanup.keep: "true" } } }` |
| Container | `docker run --label cleanup.keep=true …` (or `docker create`) | `services: { svc: { labels: { cleanup.keep: "true" } } }` |

Compose, in full:

```yaml
services:
  db:
    image: postgres:17
    labels:
      cleanup.keep: "true"        # protects this container's image and volumes
    volumes:
      - pgdata:/var/lib/postgresql/data
volumes:
  pgdata:
    labels:
      cleanup.keep: "true"        # protects the volume even with no container
```

Labels cannot be added to an existing image, volume or container. To protect
something that already exists: rebuild the image with `--label`, or re-tag
through a one-line Dockerfile `FROM old` + `LABEL cleanup.keep=true`. For a
volume, create a labeled volume and copy the data in. Or start a labeled
container that mounts it (`docker create --label cleanup.keep=true -v vol:/d
busybox true`). A stopped container is enough.

Check what is protected: `cleanup.sh` (dry-run) prints a
`protected (cleanup.keep=true)` line for each labeled item. Or run
`docker images --filter label=cleanup.keep=true`,
`docker volume ls --filter label=cleanup.keep=true` or
`docker ps -a --filter label=cleanup.keep=true`.

## What the script guarantees

- A labeled **image** is never removed, in any mode. A `LABEL` in a base image
  is inherited, so images built `FROM` it are protected too.
- A labeled **volume** is never removed, even with `--include-volumes`.
- A labeled **container** protects the image it runs and every volume it mounts,
  even if those carry no label themselves. The script never removes containers
  at all.
- Separately from labels, nothing a container (running or stopped) references
  is removed, and removals never use `--force`, so Docker refuses anything
  that gained a container since the plan was built.
- Dry-run and `--apply` compute the same plan. Dry-run lists every protected
  item, so you can see the protocol working before anything is removed.

## The build-cache exception

**Build cache cannot carry a label.** BuildKit records have no user labels, so
age is the only rule: records unused for longer than `--docker-cache-until`
(default `96h`) are pruned. Do not expect a label to save cache. If a build must
stay fast, rebuild it within the window, or accept a slower first build after a
prune. Labeling the resulting image keeps the image, not its build cache.

## Err toward remaking

Keep disk usage low by preferring things you can remake or reload:

- Prefer artifacts that can be rebuilt or re-pulled from committed source (a
  Dockerfile or compose file in a repo) over local-only state.
- Do not treat local Docker state as precious. If losing something would hurt,
  either label it or make it reproducible. Never exempt the whole disk from
  cleanup.
- Label sparingly. Every label is disk that the guard can no longer reclaim
  when the VM is full.
