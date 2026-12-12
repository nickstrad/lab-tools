#!/usr/bin/env bash
# Export one trusted Mermaid source using the local Mermaid CLI.
set -euo pipefail
if [[ $# != 2 || ! $1 =~ \.(mmd|mermaid)$ || ! $2 =~ \.(svg|png|html)$ ]]; then
  echo "usage: export.sh SOURCE.mmd OUTPUT.{svg,png,html}" >&2
  exit 2
fi
command -v mmdc >/dev/null || { echo 'Install @mermaid-js/mermaid-cli and put mmdc on PATH' >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
format=${2##*.}
args=()
if [[ -n ${DRAW_VISUAL_PUPPETEER_CONFIG:-} ]]; then
  args+=(-p "$DRAW_VISUAL_PUPPETEER_CONFIG")
fi
if [[ $format == html ]]; then
  format=svg
fi
mmdc -i "$(realpath -- "$1")" -o "$tmp/view.$format" "${args[@]}"
test -s "$tmp/view.$format"
if [[ $2 == *.html ]]; then
  {
    cat <<'HTML'
<!doctype html>
<html lang="en"><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Architecture diagram</title>
<style>
body {font: 1rem system-ui; margin: 1rem}
label {position: sticky; left: 1rem; top: 0; background: white}
img {display: block; width: 100%; margin-top: 1rem}
body:has(input:checked) img {width: 200%}
</style>
<label><input type="checkbox"> Zoom to 200%</label>
HTML
    printf '<img alt="Technical diagram" src="data:image/svg+xml;base64,'
    base64 -w0 "$tmp/view.svg"
    printf '"></html>\n'
  } > "$tmp/view.html"
fi
cp -- "$tmp/view.${2##*.}" "$2"
