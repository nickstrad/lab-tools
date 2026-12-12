#!/usr/bin/env bash
# Refresh or verify native Mermaid fences, leaving terminal embeds alone.
set -euo pipefail
source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/snapshot" && pwd)
bin_dir="${DRAW_VISUAL_HOME:-$HOME/.local/share/draw-visual}/bin"
mkdir -p "$bin_dir"
go -C "$source_dir" build -buildvcs=false -mod=readonly -o "$(realpath "$bin_dir")/diagram-embed" ./cmd/embed
exec "$bin_dir/diagram-embed" "$@"
