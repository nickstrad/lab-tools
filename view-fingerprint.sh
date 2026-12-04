#!/bin/sh
printf '\n== identity ==\n'
whoami
id
printf 'HOME=%s\nSHELL=%s\n' "$HOME" "${SHELL:-unknown}"
getent passwd "$(id -u)" | cut -d: -f1,6,7
printf '\n== OS and kernel ==\n'
cat /etc/os-release
uname -r
printf '\n== systemd ==\n'
if command -v systemctl >/dev/null 2>&1; then systemctl --version | head -n 1; else printf 'systemctl absent\n'; fi
printf '\n== sudo probe ==\n'
if [ "$(id -u)" -eq 0 ]; then
  printf 'root session; sudo not needed (do not infer normal login privilege)\n'
elif ! command -v sudo >/dev/null 2>&1; then
  printf 'sudo absent\n'
elif sudo -n true 2>/dev/null; then
  printf 'noninteractive sudo works NOW; may be passwordless or a cached credential\n'
else
  printf 'noninteractive sudo unavailable; password required or not permitted\n'
fi
printf '\n== optional tool versions ==\n'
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
printf '\n== Docker membership ==\n'
id -nG
getent group docker || true
printf '\n== filesystem and memory ==\n'
df -hT /
free -h
printf '\n== current shell process ==\n'
ps -p "$PPID" -o comm=
