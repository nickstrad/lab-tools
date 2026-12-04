# Optional — Lease and timing boundaries

Compare a query that already holds a backend lease with one waiting for its first lease, using the [pinned lease source](https://github.com/nickstrad/mini-gateway/blob/8d7e13a90e020b85dfddd9f5af875f48604b464e/internal/proxy/lease.go).

Go tool idea: Report queue wait, active leases and end-to-end durations from the same observation window; include sample counts and unknown fields.

Blog seed: My database was idle, but my request was still waiting. Use a measured example if available; otherwise label the request-path diagram conceptual.
