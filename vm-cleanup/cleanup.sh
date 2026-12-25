#!/usr/bin/env bash
# cleanup.sh: evidence-based disk cleanup for a lab VM (Go build cache + Docker).
#
# POLICY (what this script removes, and nothing else):
#   Go       Clear the Go build cache (GOCACHE). It is a pure, rebuildable cache.
#   Docker   Build cache: prune records unused for longer than --docker-cache-until
#            (default 96h), via `docker builder prune --all --filter until=...`.
#            Images: remove dangling images, and remove tagged images that no
#            container (running or stopped) references AND whose age exceeds
#            --image-max-age-days (default 7). Age counts from the newer of the
#            image's Created time and its local LastTagTime (last pull/build/tag),
#            because Docker keeps no image last-used time.
#            Volumes: REPORT ONLY by default. --include-anon-volumes removes
#            anonymous (64-hex) volumes no container references, older than
#            --volume-min-age-hours (default 12). --include-volumes removes every
#            unreferenced volume older than that age.
#   Never    Running or stopped containers, anything a container references,
#            `docker system prune`, and anything labeled cleanup.keep=true.
#
# PROTECTION LABEL: cleanup.keep=true
#   The canonical statement of the protocol is PROTOCOL.md beside this script
#   (lab-tools repo: vm-cleanup/PROTOCOL.md). In short:
#   - an image labeled cleanup.keep=true is never removed;
#   - a volume labeled cleanup.keep=true is never removed, even with --include-volumes;
#   - a container labeled cleanup.keep=true protects the image it runs and the
#     named volumes it mounts (containers themselves are never removed anyway);
#   - build cache cannot carry a label: the age threshold is its only rule.
#   Unlabeled means prunable under the rules above. There is no name list here.
#   Dry-run and --apply compute the same plan and both list protected items.
#
# MODES: dry-run by default (prints evidence and estimated reclaim, removes
# nothing). --apply removes the plan and prints before/after `df -h /` and
# per-category reclaimed amounts. The last line is always
#   ACTIONS: <category>(<amount>) ...
# which the disk guard copies into its last-action record.
#
# Exit status: 0 success, 1 a removal step failed (others still ran),
# 2 usage error or missing dependency, 3 another cleanup.sh run holds the lock.
set -euo pipefail

readonly KEEP_LABEL="cleanup.keep"
readonly KEEP_VALUE="true"
readonly LOCK_FILE="/run/lock/vm-cleanup.lock"

apply=0
do_go=1
do_docker=1
docker_cache_until="96h"
image_max_age_days=7
volume_min_age_hours=12
include_anon_volumes=0
include_volumes=0

usage() {
  cat <<'EOF'
Usage: cleanup.sh [--apply] [options]

  --apply                      Remove the plan (default: dry-run, removes nothing).
  --docker-cache-until DUR     Build-cache age threshold, whole hours like 96h (default 96h).
  --image-max-age-days N       Unreferenced tagged images older than N days are removed (default 7).
  --include-anon-volumes       Also remove unreferenced anonymous volumes older than the volume age.
  --include-volumes            Also remove every unreferenced volume older than the volume age.
  --volume-min-age-hours N     Minimum volume age for either volume option (default 12).
  --no-go                      Skip the Go build cache.
  --no-docker                  Skip all Docker categories.
  -h, --help                   Show this help.

Anything labeled cleanup.keep=true is protected; see PROTOCOL.md.
EOF
}

die_usage() { echo "cleanup.sh: $*" >&2; usage >&2; exit 2; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    --apply) apply=1 ;;
    --docker-cache-until) [[ $# -ge 2 ]] || die_usage "$1 needs a value"; docker_cache_until="$2"; shift ;;
    --image-max-age-days) [[ $# -ge 2 ]] || die_usage "$1 needs a value"; image_max_age_days="$2"; shift ;;
    --volume-min-age-hours) [[ $# -ge 2 ]] || die_usage "$1 needs a value"; volume_min_age_hours="$2"; shift ;;
    --include-anon-volumes) include_anon_volumes=1 ;;
    --include-volumes) include_volumes=1 ;;
    --no-go) do_go=0 ;;
    --no-docker) do_docker=0 ;;
    -h|--help) usage; exit 0 ;;
    *) die_usage "unknown argument: $1" ;;
  esac
  shift
done

[[ "$docker_cache_until" =~ ^[1-9][0-9]*h$ ]] || die_usage "--docker-cache-until must be whole hours, like 96h"
[[ "$image_max_age_days" =~ ^[1-9][0-9]*$ ]] || die_usage "--image-max-age-days must be a positive integer"
[[ "$volume_min_age_hours" =~ ^[1-9][0-9]*$ ]] || die_usage "--volume-min-age-hours must be a positive integer"

mode_name() { if [[ $apply -eq 1 ]]; then echo "APPLY"; else echo "DRY-RUN"; fi; }
used_bytes() { df -B1 --output=used / | tail -1 | tr -dc '0-9'; }
human() { numfmt --to=si --suffix=B --format='%.1f' -- "${1:-0}" 2>/dev/null || echo "${1:-0}B"; }
section() { printf '\n== %s ==\n' "$*"; }

failures=0
actions=()

# One run at a time: the disk guard and a human may both call this script.
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
  echo "cleanup.sh: another run holds $LOCK_FILE" >&2
  echo "ACTIONS: none (locked)"
  exit 3
fi

echo "cleanup.sh $(mode_name) on $(hostname) at $(date -u +%FT%TZ)"
echo "policy: go-cache=$([[ $do_go -eq 1 ]] && echo on || echo off)" \
  "docker=$([[ $do_docker -eq 1 ]] && echo on || echo off)" \
  "build-cache-until=$docker_cache_until image-max-age-days=$image_max_age_days" \
  "anon-volumes=$([[ $include_anon_volumes -eq 1 ]] && echo remove || echo report)" \
  "volumes=$([[ $include_volumes -eq 1 ]] && echo remove || echo report)" \
  "volume-min-age-hours=$volume_min_age_hours protect-label=$KEEP_LABEL=$KEEP_VALUE"
section "disk before"
df -h /
start_used=$(used_bytes)

# ---------------------------------------------------------------- Go cache
go_cache_dir() {
  local gobin dir=""
  for gobin in go /usr/local/go/bin/go; do
    if command -v "$gobin" >/dev/null 2>&1; then
      dir=$("$gobin" env GOCACHE 2>/dev/null || true)
      [[ -n "$dir" ]] && break
    fi
  done
  [[ -n "$dir" && "$dir" != "off" ]] || dir="${HOME:-/root}/.cache/go-build"
  echo "$dir"
}

run_go() {
  section "Go build cache"
  local dir size_b newest
  dir=$(go_cache_dir)
  if [[ ! -d "$dir" ]]; then
    echo "absent: $dir (nothing to do)"
    return
  fi
  # Refuse anything that is not recognizably a Go build cache.
  if ! grep -qs "Go build system" "$dir/README"; then
    echo "SKIP: $dir has no Go cache README; refusing to delete it"
    failures=$((failures + 1))
    return
  fi
  size_b=$(du -sb "$dir" 2>/dev/null | cut -f1) || true
  size_b=${size_b:-0}
  newest=$(find "$dir" -maxdepth 1 -type d -printf '%TY-%Tm-%Td %TH:%TM\n' 2>/dev/null | sort | tail -1)
  echo "evidence: $dir holds $(human "$size_b"); newest entry written $newest UTC"
  echo "rule: the Go build cache is always rebuildable; it is cleared whole"
  if [[ $apply -eq 0 ]]; then
    echo "would remove: $dir ($(human "$size_b"))"
    actions+=("go-build-cache(would:$(human "$size_b"))")
    return
  fi
  local before after
  before=$(used_bytes)
  rm -rf "$dir" || { echo "error: rm -rf $dir failed" >&2; failures=$((failures + 1)); }
  after=$(used_bytes)
  echo "removed: $dir; df reclaimed $(human $((before - after)))"
  actions+=("go-build-cache($(human "$size_b"))")
}

# ---------------------------------------------------------------- Docker plan
# jq helpers: docker size strings -> bytes, docker timestamps -> epoch seconds.
# shellcheck disable=SC2016  # jq program, not shell expansion
readonly JQLIB='
def tobytes:
  if . == null then 0 else
    ((capture("^(?<n>[0-9.]+)\\s*(?<u>[a-zA-Z]*)$") // null) as $c
     | if $c == null then 0
       else ($c.n | tonumber) * ({"B":1,"":1,"kB":1e3,"KB":1e3,"MB":1e6,"GB":1e9,"TB":1e12,
                                  "KiB":1024,"MiB":1048576,"GiB":1073741824}[$c.u] // 1)
       end) end;
def toepoch:
  if . == null or . == "" then null else
    (try (sub("\\.[0-9]+"; "") | sub(" \\+0000 UTC$"; "Z") | sub(" "; "T") | fromdateiso8601)
     catch null) end;
def kept: (. // {}) | (.[$label] // "") == $value;
def human:
  if . >= 1e9 then "\((. / 1e8 | floor) / 10)GB"
  elif . >= 1e6 then "\((. / 1e5 | floor) / 10)MB"
  elif . >= 1e3 then "\(. / 1e3 | floor)kB" else "\(.)B" end;
'

docker_plan=""

build_docker_plan() {
  local cids containers img_ids images vol_names volumes df_json now
  now=$(date +%s)
  cids=$(docker ps -aq --no-trunc)
  if [[ -n "$cids" ]]; then
    # shellcheck disable=SC2086
    containers=$(docker inspect $cids | jq -c '[.[] | {
        id: .Id, name: (.Name | ltrimstr("/")), image: .Image, state: .State.Status,
        labels: (.Config.Labels // {}),
        volumes: [.Mounts[]? | select(.Type == "volume") | .Name]}]')
  else
    containers='[]'
  fi
  img_ids=$(docker images -a --no-trunc --format '{{.ID}}' | sort -u)
  if [[ -n "$img_ids" ]]; then
    # shellcheck disable=SC2086
    images=$(docker image inspect $img_ids | jq -c '[.[] | {
        id: .Id, tags: (.RepoTags // []), created: .Created,
        lasttag: (.Metadata.LastTagTime // ""), labels: (.Config.Labels // {})}]')
  else
    images='[]'
  fi
  vol_names=$(docker volume ls -q)
  if [[ -n "$vol_names" ]]; then
    # shellcheck disable=SC2086
    volumes=$(docker volume inspect $vol_names | jq -c '[.[] | {name: .Name, created: .CreatedAt, labels: (.Labels // {})}]')
  else
    volumes='[]'
  fi
  df_json=$(docker system df -v --format json)

  docker_plan=$(jq -n -c "$JQLIB"'
    ($cs | map(select(.labels | kept))) as $keepc
    | ($cs | map(.image) | unique) as $refimg
    | ($cs | map(.volumes[]) | unique) as $refvol
    | ($keepc | map(.image) | unique) as $keepc_img
    | ($keepc | map(.volumes[]) | unique) as $keepc_vol
    | ([$df.Images[]? | {key: .ID, value: (.UniqueSize | tobytes)}] | from_entries) as $uniq
    | ([$df.Volumes[]? | {key: .Name, value: (.Size | tobytes)}] | from_entries) as $vsize
    | ($maxage * 86400) as $img_limit
    | ($vhours * 3600) as $vol_limit
    | ($bchours * 3600) as $bc_limit
    | {
      protected_containers: [$keepc[] | {name, state, image, volumes}],
      images: [$imgs[]
        | . as $i
        | ([(.created | toepoch), (.lasttag | toepoch)] | map(select(. != null)) | max) as $ref_t
        | {id, tags, created, lasttag, unique: ($uniq[.id] // 0),
           age_s: (if $ref_t == null then null else ($now - $ref_t) end),
           age_days: (if $ref_t == null then null else (($now - $ref_t) / 86400 * 10 | floor) / 10 end),
           dangling: ((.tags | length) == 0),
           referenced: (.id as $id | $refimg | index($id) != null),
           protect: (if (.labels | kept) then "image label"
                     elif (.id as $id | $keepc_img | index($id) != null) then "labeled container"
                     else null end)}
        | .action = (if .protect != null then "protected"
                     elif .referenced then "keep (container references it)"
                     elif .dangling then "remove (dangling)"
                     elif .age_s == null then "keep (age unknown)"
                     elif .age_s > $img_limit then "remove (unreferenced, older than limit)"
                     else "keep (younger than limit)" end)],
      volumes: [$vols[]
        | (.created | toepoch) as $t
        | {name, size: ($vsize[.name] // 0), created,
           age_hours: (if $t == null then null else (($now - $t) / 360 | floor) / 10 end),
           anon: (.name | test("^[0-9a-f]{64}$")),
           referenced: (.name as $n | $refvol | index($n) != null),
           protect: (if (.labels | kept) then "volume label"
                     elif (.name as $n | $keepc_vol | index($n) != null) then "labeled container"
                     else null end)}
        | .old = (.age_hours != null and .age_hours * 3600 > $vol_limit)
        | .action = (if .protect != null then "protected"
                     elif .referenced then "keep (container mounts it)"
                     elif (.old | not) then "keep (younger than limit)"
                     elif $incvol == 1 then "remove (unreferenced)"
                     elif $incanon == 1 and .anon then "remove (unreferenced anonymous)"
                     elif .anon then "report (unreferenced anonymous; --include-anon-volumes removes)"
                     else "report (unreferenced; --include-volumes removes)" end)],
      cache: [$df.BuildCache[]?
        | ((.LastUsedAt | toepoch) // (.CreatedAt | toepoch)) as $t
        | {id: .ID, type: .CacheType, size: (.Size | tobytes), in_use: (.InUse == "true"),
           shared: (.Shared == "true"), last_used: (if .LastUsedAt == "" then "never" else .LastUsedAt end),
           created: .CreatedAt, description: .Description,
           age_hours: (if $t == null then null else (($now - $t) / 360 | floor) / 10 end)}
        | .action = (if .in_use then "keep (in use)"
                     elif .age_hours == null then "keep (age unknown)"
                     elif .age_hours * 3600 > $bc_limit then "remove (unused longer than limit)"
                     else "keep (used recently)" end)]
    }' \
    --argjson cs "$containers" --argjson imgs "$images" --argjson vols "$volumes" \
    --argjson df "$df_json" --argjson now "$now" \
    --argjson maxage "$image_max_age_days" --argjson vhours "$volume_min_age_hours" \
    --argjson bchours "${docker_cache_until%h}" \
    --argjson incvol "$include_volumes" --argjson incanon "$include_anon_volumes" \
    --arg label "$KEEP_LABEL" --arg value "$KEEP_VALUE")
}

print_protected() {
  section "Docker: protected ($KEEP_LABEL=$KEEP_VALUE)"
  jq -r "$JQLIB"'
    ([.protected_containers[] | "protected (\($label)=\($value)) container \(.name) [\(.state)]; also protects its image and volumes: \(.volumes | join(", ") | if . == "" then "-" else . end)"]
     + [.images[] | select(.protect != null) | "protected (\($label)=\($value)) image \(.tags | join(",") | if . == "" then "<none>" else . end) \(.id[7:19]) via \(.protect)"]
     + [.volumes[] | select(.protect != null) | "protected (\($label)=\($value)) volume \(.name) \(.size | human) via \(.protect)"])
    | if length == 0 then "none found (no container, image or volume carries the label)" else .[] end' \
    --arg label "$KEEP_LABEL" --arg value "$KEEP_VALUE" <<<"$docker_plan"
}

print_cache_plan() {
  section "Docker build cache (unused longer than $docker_cache_until)"
  jq -r "$JQLIB"'
    [.cache[] | select(.action | startswith("remove"))] as $r
    | "records: \(.cache | length) total, \(.cache | map(select(.in_use)) | length) in use, \($r | length) older than the limit",
      "label protection: none possible (build cache carries no labels; age is the only rule)",
      ($r | sort_by(-.size) | .[] | "  candidate \(.id[0:12]) \(.size | human) last-used=\(.last_used) age=\(.age_hours)h \(.type) \(.description[0:60])"),
      "estimated reclaim: \($r | map(.size) | add // 0 | human) (record sum; shared records may not all free)"' <<<"$docker_plan"
}

print_image_plan() {
  section "Docker images (dangling, or unreferenced and older than $image_max_age_days days)"
  jq -r "$JQLIB"'
    [.images[] | select(.action | startswith("remove"))] as $r
    | "images: \(.images | length) IDs; \(.images | map(select(.referenced)) | length) referenced by a container; \($r | length) to remove; \(.images | map(select(.action == "keep (younger than limit)")) | length) unreferenced but younger than the limit",
      ($r | sort_by(-.unique) | .[] | "  candidate \(.id[7:19]) \(.tags | join(",") | if . == "" then "<none>" else . end) unique=\(.unique | human) age=\(.age_days)d created=\(.created[0:19]) last-tagged=\(.lasttag[0:19]) containers=0 -> \(.action)"),
      "estimated reclaim: at least \($r | map(.unique) | add // 0 | human) (unique bytes; layers shared only among removed images free too)"' <<<"$docker_plan"
}

print_volume_plan() {
  section "Docker volumes (report only unless --include-anon-volumes / --include-volumes)"
  jq -r "$JQLIB"'
    [.volumes[] | select(.action | startswith("remove"))] as $r
    | [.volumes[] | select(.action | startswith("report"))] as $rep
    | "volumes: \(.volumes | length); \(.volumes | map(select(.referenced)) | length) mounted by a container; \(.volumes | map(select(.action == "keep (younger than limit)")) | length) unreferenced but younger than \($vhours)h; \($r | length) to remove; \($rep | length) reported only",
      ($r | sort_by(-.size) | .[] | "  candidate \(.name) \(.size | human) age=\(.age_hours)h -> \(.action)"),
      ($rep | sort_by(-.size) | .[] | "  report \(.name) \(.size | human) age=\(.age_hours)h -> \(.action)"),
      "estimated reclaim: \($r | map(.size) | add // 0 | human); reported-only total \($rep | map(.size) | add // 0 | human)"' \
    --argjson vhours "$volume_min_age_hours" <<<"$docker_plan"
}

apply_cache() {
  local est before after out
  est=$(jq '[.cache[] | select(.action | startswith("remove")) | .size] | add // 0 | floor' <<<"$docker_plan")
  if [[ "$est" == "0" ]]; then
    echo "nothing to prune"
    return
  fi
  if [[ $apply -eq 0 ]]; then
    actions+=("docker-build-cache(would:$(human "$est"))")
    return
  fi
  before=$(used_bytes)
  if out=$(docker builder prune --all --force --filter "until=$docker_cache_until" 2>&1); then
    echo "$out" | tail -3
  else
    echo "error: docker builder prune failed: $out" >&2
    failures=$((failures + 1))
  fi
  after=$(used_bytes)
  echo "df reclaimed $(human $((before - after)))"
  actions+=("docker-build-cache($(human $((before - after))))")
}

apply_images() {
  local ids before after removed=0 id tags tag
  ids=$(jq -r '.images[] | select(.action | startswith("remove")) | .id' <<<"$docker_plan")
  if [[ -z "$ids" ]]; then
    echo "nothing to remove"
    return
  fi
  if [[ $apply -eq 0 ]]; then
    actions+=("docker-images(would:$(wc -l <<<"$ids"))")
    return
  fi
  before=$(used_bytes)
  while read -r id; do
    # Remove tags one by one (never -f): Docker itself refuses if a container
    # appeared since the plan was built. The last tag removed deletes the image.
    tags=$(jq -r --arg id "$id" '.images[] | select(.id == $id) | .tags[]' <<<"$docker_plan")
    if [[ -z "$tags" ]]; then
      if docker image rm "$id" >/dev/null 2>&1; then
        removed=$((removed + 1))
      else
        echo "error: could not remove $id" >&2; failures=$((failures + 1))
      fi
      continue
    fi
    local ok=1
    while read -r tag; do
      docker image rm "$tag" >/dev/null 2>&1 || { echo "error: could not remove $tag" >&2; ok=0; }
    done <<<"$tags"
    if [[ $ok -eq 1 ]]; then removed=$((removed + 1)); else failures=$((failures + 1)); fi
  done <<<"$ids"
  after=$(used_bytes)
  echo "removed $removed image IDs; df reclaimed $(human $((before - after)))"
  actions+=("docker-images(${removed}:$(human $((before - after))))")
}

apply_volumes() {
  local names before after removed=0 name
  names=$(jq -r '.volumes[] | select(.action | startswith("remove")) | .name' <<<"$docker_plan")
  if [[ -z "$names" ]]; then
    echo "nothing to remove"
    return
  fi
  if [[ $apply -eq 0 ]]; then
    actions+=("docker-volumes(would:$(wc -l <<<"$names"))")
    return
  fi
  before=$(used_bytes)
  while read -r name; do
    # docker volume rm refuses a volume that a container uses (no --force).
    if docker volume rm "$name" >/dev/null 2>&1; then
      removed=$((removed + 1))
    else
      echo "error: could not remove volume $name" >&2; failures=$((failures + 1))
    fi
  done <<<"$names"
  after=$(used_bytes)
  echo "removed $removed volumes; df reclaimed $(human $((before - after)))"
  actions+=("docker-volumes(${removed}:$(human $((before - after))))")
}

run_docker() {
  if ! command -v docker >/dev/null 2>&1; then
    section "Docker"; echo "docker CLI not found; skipping Docker"; return
  fi
  if ! command -v jq >/dev/null 2>&1; then
    section "Docker"; echo "error: jq is required for the Docker part" >&2; failures=$((failures + 1)); return
  fi
  if ! docker info >/dev/null 2>&1; then
    section "Docker"; echo "error: cannot reach the Docker daemon" >&2; failures=$((failures + 1)); return
  fi
  build_docker_plan
  print_protected
  # Order: images before build cache, so cache records that only removed
  # images held become prunable in the same pass; volumes last.
  print_image_plan; apply_images
  print_cache_plan; apply_cache
  print_volume_plan; apply_volumes
}

[[ $do_go -eq 1 ]] && run_go
[[ $do_docker -eq 1 ]] && run_docker

section "disk after"
df -h /
end_used=$(used_bytes)
if [[ $apply -eq 1 ]]; then
  echo "total df reclaimed: $(human $((start_used - end_used))) (concurrent writers can skew per-category figures)"
else
  echo "dry-run: nothing was removed"
fi
if [[ ${#actions[@]} -eq 0 ]]; then
  echo "ACTIONS: none"
else
  echo "ACTIONS: ${actions[*]}"
fi
[[ $failures -eq 0 ]] || exit 1
