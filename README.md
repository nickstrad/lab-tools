# Lab Tools

Small shell utilities for Linux lab machines.

## Disk usage

`disk-usage.sh` shows filesystem capacity for the requested directories and
lists their largest immediate entries, including the total. Each scan stays
on the starting filesystem. With no arguments it scans the current directory.

```sh
./disk-usage.sh
./disk-usage.sh "$HOME" /var/log
./disk-usage.sh --docker "$HOME"
```

Run it on Linux with Bash and GNU coreutils. The optional Docker report
requires the Docker CLI and access to the local daemon at
`/var/run/docker.sock`. An incomplete report exits with status 1. Invalid
options or directory arguments exit with status 2.

The script adapts the reporting portions of a lab VM disk guard and a
companion disk usage script. It reads usage data and prints to the terminal.

## Ubuntu terminal tools

```sh
./install-shell-tools.sh --dry-run
sudo ./install-shell-tools.sh
```

The installer adapts the APT package list from a lab VM bootstrap script.
It checks for fzf, ripgrep, fd, zoxide, Delta, GitHub CLI, bat, eza, btop,
tmux, direnv, hyperfine, jq, unzip, Starship, Lazygit, and Glow. It skips
commands already on PATH, lists packages with no APT candidate, and installs
the remaining packages from your configured repositories. Ubuntu provides
fd as `fdfind` and bat as `batcat`.

A normal run refreshes the APT indexes and uses APT's usual confirmation
prompt. A dry run uses the current indexes without refreshing them or
installing packages. Packages reported as unavailable in a dry run may
appear after the indexes are refreshed. The installer only changes the
system through APT.

## Perplexity search

`pplx-search` searches the web through the Perplexity search API. It requires
Go 1.26 or newer to build and reads its token from `PERPLEXITY_API_KEY`.
Set that variable in your environment before running it; the token is never
accepted as an argument.

```sh
cd pplx-search
go build
# Or install on your Go binary path:
go install github.com/nickstrad/lab-tools/pplx-search@latest

./pplx-search -n 5 Go release notes
./pplx-search --json --domain go.dev --domain golang.org Go tutorials
printf '%s\n' 'recent astronomy discoveries' | ./pplx-search --json
```

Put flags before query words. `-n` and `--max-results` select the number of
results (default 10, clamped to 1–10). Repeat `--domain` to filter domains.
Without query arguments, the tool reads piped stdin. Default output shows
numbered titles, URLs, and snippets; `--json` emits only an array of those
fields, including `[]` when there are no results. Errors go to stderr and
exit nonzero. Requests have a 30-second deadline and retry once after a
brief delay on HTTP 429 or 5xx. Redirects are rejected to protect the token.
