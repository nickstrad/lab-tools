# Learning scripts

One-off scripts written while learning how this system works. Each one only
reads from the host. Reports use DuckDB, following [duckdb-style.md](../duckdb-style.md).

| Script | What it shows |
| --- | --- |
| [os-layers.sh](os-layers.sh) | Ubuntu release, kernel release, architecture and detected virtualization. |
| [linux-perf-60s.sh](linux-perf-60s.sh) | The ten first-minute Linux performance commands from Netflix (uptime, dmesg, vmstat, mpstat, pidstat, iostat, free, sar, top), each with its command, what it helps with, a column guide and a parsed table. `-n SAMPLES` sets the one-second samples (default 5). Needs sysstat: `sudo ./install-shell-tools.sh`. |
| [Systems Performance lessons](https://github.com/nickstrad/distributed-systems-algorithms/blob/main/systems-performance/README.md) | Daily experiments and reusable tools. |

Run from the repository root:

```sh
./learn/os-layers.sh
./learn/linux-perf-60s.sh
./learn/linux-perf-60s.sh -n 10
```
