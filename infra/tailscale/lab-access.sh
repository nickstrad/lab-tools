#!/usr/bin/env bash
set -euo pipefail

case "${1:-}" in
  status)
    tailscale status
    printf '\nServe routes\n'
    tailscale serve status
    printf '\nFunnel routes\n'
    tailscale funnel status
    ;;
  grafana-serve)
    curl --max-time 5 -fsS http://127.0.0.1:13000/api/health
    sudo tailscale serve --bg --https=443 http://127.0.0.1:13000
    tailscale serve status
    ;;
  *)
    printf 'Usage: %s {status|grafana-serve}\n' "$0" >&2
    exit 2
    ;;
esac
