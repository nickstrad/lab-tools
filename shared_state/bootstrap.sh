#!/usr/bin/env bash
# Set up the shared_state pattern on this host from a lab-tools checkout.
# Safe to re-run: it creates missing folders and files and never overwrites an
# existing one, except that it rebuilds the sstate binary in --bin each run.
# See shared_state/README.md; the sstate tool's README is the source of truth.
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: shared_state/bootstrap.sh [--root DIR] [--bin DIR] [--plan SLUG] [--actor ID] [--no-kb]

  --root DIR    shared_state folder to create or complete (default ~/AI/shared_state)
  --bin DIR     where to install the sstate binary (default ~/.local/bin)
  --plan SLUG   also create a first plan folder <root>/<SLUG> with its database
  --actor ID    identity recorded for the plan creation (default $SSTATE_ACTOR or "bootstrap")
  --no-kb       skip the kb store even if the kb CLI is installed

Steps: folders and protocol copy, agent_work stamped from this repo, optional
kb store, sstate built from this repo (Go 1.26+, no cgo), the tool's own
quickstart as a claim/release round trip on a scratch folder, optional first plan.
EOF
}

root="$HOME/AI/shared_state"; bin="$HOME/.local/bin"; plan=""; actor="${SSTATE_ACTOR:-bootstrap}"; kb=1
while [ $# -gt 0 ]; do
  case "$1" in
    --root) root=${2:?--root needs a value}; shift 2;;
    --bin) bin=${2:?--bin needs a value}; shift 2;;
    --plan) plan=${2:?--plan needs a value}; shift 2;;
    --actor) actor=${2:?--actor needs a value}; shift 2;;
    --no-kb) kb=0; shift;;
    -h|--help) usage; exit 0;;
    *) echo "bootstrap: unknown argument: $1" >&2; usage >&2; exit 2;;
  esac
done

if [ -n "$plan" ] && ! printf '%s' "$plan" | grep -Eqx '[a-z0-9][a-z0-9._-]{0,63}'; then
  echo "bootstrap: --plan must be a slug: lowercase [a-z0-9][a-z0-9._-]{0,63} (got: $plan)" >&2; exit 2
fi
repo=$(cd "$(dirname "$0")/.." && pwd)
[ -f "$repo/sstate/go.mod" ] && [ -f "$repo/agent_work/README.md" ] \
  || { echo "bootstrap: $repo is not a lab-tools checkout" >&2; exit 1; }
step() { printf '\n== %s\n' "$*"; }
copy_new() { if [ -e "$2" ]; then echo "keep   $2 (exists)"; else cp "$1" "$2"; echo "create $2"; fi; }

step "folders and protocol in $root"
mkdir -p "$root"
copy_new "$repo/shared_state/PROTOCOL.md" "$root/README.md"

step "agent_work workbench"
if [ -e "$root/agent_work" ]; then
  echo "keep   $root/agent_work (exists)"
else
  cp -R "$repo/agent_work/templates" "$root/agent_work"
  cp "$repo/agent_work/README.md" "$root/agent_work/PROTOCOL.md"
  rm -rf "$root/agent_work/kb"   # inside shared_state the kb store is rooted at $root
  echo "create $root/agent_work"
fi

step "kb store"
if [ "$kb" = 1 ] && command -v kb >/dev/null 2>&1; then
  kb init --root "$root" --model none
else
  echo "skip   (kb CLI not installed or --no-kb; see https://github.com/nickstrad/kb)"
fi

step "build sstate from $repo/sstate"
command -v go >/dev/null 2>&1 || { echo "bootstrap: Go 1.26+ is required to build sstate" >&2; exit 1; }
mkdir -p "$bin"
(cd "$repo/sstate" && CGO_ENABLED=0 go build -trimpath -o "$bin/sstate" ./cmd/sstate)
echo "built  $bin/sstate"

step "verify: the tool's quickstart (claim, contention, release, complete, export) on a scratch folder"
scratch=$(mktemp -d "${TMPDIR:-/tmp}/sstate-bootstrap.XXXXXX")
SSTATE="$bin/sstate" sh "$repo/sstate/examples/quickstart.sh" "$scratch/coord" >"$scratch/quickstart.log" 2>&1 \
  || { echo "bootstrap: quickstart FAILED; log: $scratch/quickstart.log" >&2; exit 1; }
tail -1 "$scratch/quickstart.log"
rm -rf "$scratch"

if [ -n "$plan" ]; then
  step "first plan: $root/$plan"
  dir="$root/$plan"
  if [ -e "$dir/state.db" ]; then
    echo "keep   $dir/state.db (exists)"
  else
    mkdir -p "$dir/queries" "$dir/locks"
    for q in "$repo/shared_state/templates/plan-dir/queries/"*; do copy_new "$q" "$dir/queries/$(basename "$q")"; done
    "$bin/sstate" init --dir "$dir"
    "$bin/sstate" plan create --dir "$dir" --actor "$actor" "$plan"
    "$bin/sstate" export --dir "$dir" --plan "$plan" --out "$dir/BOARD.md"
  fi
fi

step "next"
cat <<EOF
- Paste $repo/shared_state/AGENTS-snippet.md into this host's AGENTS.md / CLAUDE.md (fill the placeholders).
- Make sure $bin is on PATH for every agent.
- Add chunks with sstate (see $repo/sstate/README.md and examples/example-plan.md).
EOF
