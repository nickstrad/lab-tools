#!/bin/sh
# Collect the fingerprint into an in-memory DuckDB table; no files are created.
if ! command -v duckdb >/dev/null 2>&1; then
  printf 'view-fingerprint: duckdb CLI is required\n' >&2
  exit 1
fi

parent_pid=$PPID
{
  printf '.mode box\nCREATE TABLE fingerprint (section VARCHAR, detail VARCHAR);\n'
  section=
  emit() {
    # Escape SQL string literals, keeping each output line as a separate row.
    while IFS= read -r line || [ -n "$line" ]; do
      escaped=$(printf '%s' "$line" | sed "s/'/''/g")
      printf "INSERT INTO fingerprint VALUES ('%s', '%s');\n" "$section" "$escaped"
    done
  }
  section=Identity
  { whoami; id; printf 'HOME=%s\nSHELL=%s\n' "$HOME" "${SHELL:-unknown}"; getent passwd "$(id -u)" | cut -d: -f1,6,7; } | emit
  section='OS and kernel'
  { cat /etc/os-release; uname -r; } | emit
  section=systemd
  { if command -v systemctl >/dev/null 2>&1; then systemctl --version | head -n 1; else printf 'systemctl absent\n'; fi; } | emit
  section='sudo probe'
  {
    if [ "$(id -u)" -eq 0 ]; then
      printf 'root session; sudo not needed (do not infer normal login privilege)\n'
    elif ! command -v sudo >/dev/null 2>&1; then
      printf 'sudo absent\n'
    elif sudo -n true 2>/dev/null; then
      printf 'noninteractive sudo works NOW; may be passwordless or a cached credential\n'
    else
      printf 'noninteractive sudo unavailable; password required or not permitted\n'
    fi
  } | emit
  section='optional tool versions'
  {
    for tool in docker go git jq ansible python3 curl ss ip ufw nft; do
      if command -v "$tool" >/dev/null 2>&1; then
        printf '%s: %s\n' "$tool" "$(command -v "$tool")"
        case "$tool" in
          go) timeout 5s "$tool" version 2>&1 | head -n 2 ;;
          ss|ip) timeout 5s "$tool" -V 2>&1 | head -n 2 ;;
          *) timeout 5s "$tool" --version 2>&1 | head -n 2 ;;
        esac
      else printf '%s: absent\n' "$tool"; fi
    done
  } | emit
  section='Docker membership'
  { id -nG; getent group docker || true; } | emit
  section='filesystem and memory'
  { df -hT /; free -h; } | emit
  section='current shell process'
  ps -p "$parent_pid" -o comm= | emit
  printf 'SELECT section AS "Section", detail AS "Information" FROM fingerprint;\n'
} | duckdb :memory:
