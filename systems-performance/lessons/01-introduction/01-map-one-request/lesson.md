# Chapter 1, lesson 1 — Map one mini-gateway request

**Introduction | 5–8 minutes.** Orientation introduced host and workload resource views. Today follow one accepted query across client, gateway and database; a busy pool can delay a query even with low CPU.

**Think about this:** Where can a client wait before PostgreSQL sees its query?

**Tools introduced:** [git rev-parse](../../../tools/index.md#git-rev-parse), [git grep](../../../tools/index.md#git-grep); [Bash](../../../tools/index.md#bash) for the prompt.

From the root of lab-tools, enter your local mini-gateway checkout path:

```bash
bash -c 'read -r -p "mini-gateway checkout path: " repo; bash systems-performance/lessons/01-introduction/01-map-one-request/run.sh "$repo"'
```

No running database is necessary. Without a checkout, use the source links below. The script identifies the checked-out commit and prints relevant excerpts; uncommitted changes are excluded. Reference source is pinned to 8d7e13a90e020b85dfddd9f5af875f48604b464e, not assumed to be your current revision.

1. In [lease.go](https://github.com/nickstrad/mini-gateway/blob/8d7e13a90e020b85dfddd9f5af875f48604b464e/internal/proxy/lease.go), find enqueue, dispatch and lend. Admission and lease waits happen inside the Go gateway; existing backend connections can be reused.
2. In [engine.go](https://github.com/nickstrad/mini-gateway/blob/8d7e13a90e020b85dfddd9f5af875f48604b464e/internal/shell/engine.go) and [io.go](https://github.com/nickstrad/mini-gateway/blob/8d7e13a90e020b85dfddd9f5af875f48604b464e/internal/shell/io.go), follow ActDBWrite toward writeOut. A successful socket write is not a successful database query.
3. Compare potential lease wait with backend response wait. The latter may include network, database and storage behavior; PostgreSQL may satisfy a read from memory.

This source map identifies measurement boundaries, not measured bottlenecks. Google SRE describes starting with user-visible latency and investigating internal signals: [Monitoring Distributed Systems](https://sre.google/sre-book/monitoring-distributed-systems/).

Read-only; no cleanup. [Optional follow-up](optional.md).
