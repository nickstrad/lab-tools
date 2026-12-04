# Learning scripts

One-off scripts written while learning how this system works. Each one only
reads from the host. Reports use DuckDB, following [duckdb-style.md](../duckdb-style.md).

| Script | What it shows |
| --- | --- |
| [os-layers.sh](os-layers.sh) | Ubuntu release, kernel release, architecture and detected virtualization. |
| [drive-sync/](drive-sync/README.md) | **Planned.** Syncs Systems Performance Lab lessons between Google Drive and `systems-performance/`. Unlike the scripts above, it will write files. See the [plan](drive-sync/PLAN.md). |

Run from the repository root:

```sh
./learn/os-layers.sh
```
