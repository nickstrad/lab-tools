# Disk-growth scenario write-ups

Each environment (VM) gets one file, `<env>.md`. Each scenario in that file
gets its own `##` section. The [vm-cleanup skill](../SKILL.md) adds a section
whenever its fresh evaluation finds growth that is not written up yet.

## What a scenario section contains

1. **What grows:** the thing that accumulates, and which workload produces it.
2. **Where:** paths, or the Docker category (images, build cache, volumes).
3. **Rate:** how fast it grows, measured. Example: "about 1 GB per DSA image
   build" or "refills to about 3 GB a day".
4. **Evidence:** the commands and numbers behind the rate and the risk, with
   dates. Link to saved output where it exists.
5. **Covered by `cleanup.sh`?** One of: **covered** (name the category and
   flag), **write-up only** (and why it does not fit the script's shape yet),
   or **extended on DATE** (what was added).
6. **Threshold chosen and why:** the age or size limit, and the argument for it.
   Example: "96h: DSA closing passes rebuild within 3 days".
7. **Precious-looking items:** unlabeled things that look like they should not
   be lost (named volumes with real data, images with no Dockerfile in a repo).
   For each, recommend *label it* (`cleanup.keep=true`, see
   [PROTOCOL.md](../PROTOCOL.md)) or *make it rebuildable*. Prefer rebuildable.
8. **History:** one line per run: date, mode, before/after `df`, and reclaimed
   amount per category.

Keep sections current. Correct a section in place when the facts change.
Keep the history lines: they are how the next agent estimates the rate.
