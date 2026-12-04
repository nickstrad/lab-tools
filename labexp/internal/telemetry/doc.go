// Package telemetry provides decoupled state snapshots and pluggable edge
// adapters for exporting labexp metrics without leaking telemetry frameworks
// into core domain or scheduling packages.
//
// Core packages construct plain, immutable value structs (RunRecord,
// SchedulerSnapshot) and hand them to the Emitter interface. Edge adapters
// translate those values to:
//   - OpenTelemetry Go SDK -> OTLP/HTTP -> OTel Collector -> Prometheus (OTELEmitter)
//   - Atomic finalized .csv segments for offline DuckDB analysis (CSVEmitter)
//   - Fan-out composition (MultiEmitter) or disabled no-op mode (NoopEmitter)
//
// # Bounded Cardinality Contract
//
// Every metric attribute key emitted by this package is statically restricted
// to the 8-key allowlist enforced by ValidateAttributes:
//
//	repo, experiment, kind, backend, outcome, state, resource, instance
//
// High-cardinality fields (run_id, seed, commit_sha, pod_uid, error strings)
// are never permitted as metric labels; they remain in SQLite, CSV, or logs.
//
// # OTel-to-Prometheus Metric Catalogue (for C7 Grafana Dashboards)
//
// OTELLogic exports cumulative counters, explicit-bucket histograms, and gauges
// over OTLP/HTTP (protobuf) to the in-cluster OTel Collector, whose
// prometheus_remote_write exporter converts metric names into Prometheus series
// (appending _total to monotonic counters and _bucket/_sum/_count to
// histograms):
//
//	OTel Instrument Name                         | Instrument Type  | Prometheus Series Name(s)                                                                  | Allowed Labels
//	---------------------------------------------+------------------+--------------------------------------------------------------------------------------------+---------------------------------------------
//	labexp_runs                                  | Int64Counter     | labexp_runs_total                                                                          | repo, experiment, kind, backend, outcome
//	labexp_seeds_executed                        | Int64Counter     | labexp_seeds_executed_total                                                                | repo, experiment, outcome
//	labexp_run_duration_seconds                  | Float64Histogram | labexp_run_duration_seconds_bucket, labexp_run_duration_seconds_sum, _count                | repo, experiment, kind, outcome
//	labexp_run_peak_memory_bytes                 | Int64Gauge       | labexp_run_peak_memory_bytes                                                               | repo, experiment, kind
//	labexp_run_cpu_seconds                       | Float64Counter   | labexp_run_cpu_seconds_total                                                               | repo, experiment, kind
//	labexp_experiment_last_status                | Int64Gauge       | labexp_experiment_last_status (1=passed, 0=failed, -1=incomplete/canceled/infra_error)     | repo, experiment, kind
//	labexp_experiment_last_run_timestamp_seconds | Float64Gauge     | labexp_experiment_last_run_timestamp_seconds                                               | repo, experiment, kind
//	labexp_experiment_seed_cursor                | Int64Gauge       | labexp_experiment_seed_cursor                                                              | repo, experiment
//	labexp_queue_depth                           | Int64Gauge       | labexp_queue_depth                                                                         | state (queued, running, paused_failures = items in the quarantined state)
//	labexp_item_quarantined                      | Int64Gauge       | labexp_item_quarantined (1 while quarantined or on probation)                              | repo, experiment
//	labexp_rotation_cycle                        | Int64Gauge       | labexp_rotation_cycle (current cycle number, no labels)                                    | (none)
//	labexp_budget_utilization_ratio              | Float64Gauge     | labexp_budget_utilization_ratio                                                            | resource (cpu, memory)
//	labexp_daemon_heartbeat                      | Int64Gauge       | labexp_daemon_heartbeat (always 1)                                                         | instance
package telemetry
