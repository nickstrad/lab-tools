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
