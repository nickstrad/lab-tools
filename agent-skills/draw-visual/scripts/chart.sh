#!/usr/bin/env bash
# Render small measurement sets from stdin as terminal text or SVG.
set -euo pipefail
source_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/snapshot" && pwd)
bin_dir="${DRAW_VISUAL_HOME:-$HOME/.local/share/draw-visual}/bin"
mkdir -p "$bin_dir"
go -C "$source_dir" build -buildvcs=false -mod=readonly -o "$(cd -- "$bin_dir" && pwd)/diagram-chart" ./cmd/chart
exec "$bin_dir/diagram-chart" "$@"
