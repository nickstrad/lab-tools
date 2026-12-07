# mstate

`mstate` means **multi-host state**. The short, lowercase name follows the
existing `sstate` CLI convention. It coordinates work units across Linux hosts
through one authority, using [sstate](../sstate/README.md) for leases and events.
Each project supplies its own config and plan. The first instance is
[DSA Chapters 4–6](examples/dsa-ch456/config.json); `dsa-state` remains an alias
with the original command syntax, config location and environment variable.

## Prerequisites

Every worker host needs Python 3.10+, Linux `/proc`, `CLOCK_BOOTTIME`, git,
OpenSSH (ssh/scp), and SSH keys authorized on the authority. The watchdog uses
Linux `PR_SET_CHILD_SUBREAPER` to track and reap the complete descendant tree,
including double-forks and new sessions. The authority also needs `sstate`.
Build it with Go 1.26+ from this checkout and record the tested git revision.
The DSA example pins the previously tested sstate revision; other projects
should record their own verified revision.

Pin the authority's SSH host key in a dedicated known-hosts file after verifying
its fingerprint through a trusted channel. Runtime SSH always uses BatchMode,
StrictHostKeyChecking, a ten-second connection timeout and a thirty-second RPC
deadline. Operators and their SSH accounts are trusted; this is not a hostile
multi-tenant boundary.

## Install on each host

Use the same source revision on every host. Use a checkout, or copy `mstate/` (including `examples/` and `install.py`)
and the sibling `agent_work/` directory together. The installer packages the
workbench templates under `~/.local/share/mstate/agent_work/`. From the
lab-tools root on the authority:

```sh
mkdir -p "$HOME/.local/bin"
(cd sstate && go build -o "$HOME/.local/bin/sstate" ./cmd/sstate)
python3 mstate/install.py --config-source /path/to/project-config.json --host lead
```

On each worker, with its configured name:

```sh
python3 mstate/install.py --config-source /path/to/project-config.json --host worker-a
```

The installer installs `~/.local/bin/mstate`, the `dsa-state` alias, compatibility
policy, and SHA256/revision metadata in `~/.local/share/mstate/`. Metadata records both
the implementation hash and alias hash. A compatibility installation with
`--legacy` also refreshes `~/.local/share/dsa-state/install.json`, replacing any
stale metadata from an earlier dsa-state install. It creates
`~/.config/mstate/config.json` only if absent. It sets the local state path to
`~/runs/PLAN/shared-state`, the local sstate path to `~/.local/bin/sstate`, and
the worker's known-hosts path under `~/.ssh/`. Inspect the resulting config
before initialization. The authority root remains the configured absolute path.
Installation never initializes a plan or changes existing state/config.

## Start a new project

1. Copy [the complete example config](examples/new-project/config.json) and
   [plan manifest](examples/new-project/plan.json) into your project setup files.
   The example coordinates a fictional `atlas-release` project.
2. Choose a unique `plan` slug, a new absolute authority `root`, an existing
   authority `repository` checkout for evidence checks, and one authority host.
   Add as many worker entries to `hosts` as needed. Set each installation's
   `host` and `local_root`; keep plan, root, host registry and evidence policy
   consistent across hosts.
3. Configure each worker's authority SSH `destination`, absolute `known_hosts`
   path and fixed `remote_command` argv. If several plans share an account,
   give each plan a separate config and include `--config /absolute/file` before
   `serve-stdio` in its command. Each worker command ends with
   `serve-stdio --peer WORKER-NAME`; the server replaces payload host identity
   with this configured peer. Use an authorized_keys forced command for each
   worker key when several workers share an authority account. Config validation requires each worker
   command to bind its own peer; a missing peer is accepted only for the
   single-worker compatibility case. Do not include the `--` option terminator
   in `remote_command`; configuration validation rejects it. The authority refuses
   omitted `--peer` whenever more than one worker is configured. Never expose an authority peer
   through worker SSH.
4. Set `chunk_pattern`, `slot_cap`, `ttl`, `control_ttl` and `safety_margin`.
   TTLs and margin are positive integer seconds; margin must be below TTL.
   The pattern further restricts safe ASCII sstate slugs (lowercase letters,
   numbers, dots, underscores and hyphens; at most 64 characters). It cannot
   enable filesystem paths or arbitrary Unicode IDs. `slot_cap` is the global
   number of admitted build/repair chains, with no fixed three-worker ceiling.
5. Configure `evidence`: allowed/required artifact filenames, gate field names
   and successful exit value, review file/commit/verdict fields and accepted
   verdicts, agent_work deposit policy, seat aliases with canonical companies, and review pairings. Patterns
   are full regular-expression matches against lowercase seat names. A builder
   entry in `review_pairing.exceptions` requires one of those reviewer families;
   otherwise `different_company` applies. All worker transport entries, schema
   field types, seat regexes and pairing references are validated before use. `board_title` and `cache_title` configure
   the headings in exports and caches. The template uses `maker`/`checker`,
   `decision: APPROVED`, `commit`, custom gate fields in `checks.json`, and an
   extra required `metrics.json`.
   New configs enable `evidence.agent_work`: `{"required": true,
   "file": "agent-work.json"}` and include that filename in `allowed_files`.
   Keep it out of `required_files` if uploads may precede the completion
   checklist; enqueue enforces it for every submitted run.
6. Install the config on each host, verify SSH and pinned keys, then initialize
   from the authority only:

```sh
mstate --config /path/to/lead-config.json init --plan-file /path/to/plan.json
mstate --config /path/to/lead-config.json status
```

Initialization scaffolds a missing `agent_work/` in the configured authority
`repository` from the lab-tools templates: kb, pain-points, questions, scripts,
side-quests, queries, README and COORDINATION, plus a copy of the protocol.
An existing directory is preserved in full. The saved `ROOT/plan.json` records
`agent_work.path` and `agent_work.existed` (the original observation, retained
across retries). A repository is required when the deposit policy is enabled.
Older configs without a repository record null values and skip scaffolding.
Scaffolding creates project changes for the operator to commit; mstate never
commits them. Commit the scaffold to the project base branch before admitting
workers so their worktrees inherit it. Interrupted copies can leave a hidden
`.mstate-agent-work-REQUEST-ID` staging directory; retry the original init
request to clean it and resume. Atomic publication requires Linux libc
`renameat2` with filesystem support for `RENAME_NOREPLACE`; unsupported hosts
fail closed. A standalone source without templates can initialize an existing
workbench, but needs the complete distribution to scaffold one.

`--config FILE` overrides `MSTATE_CONFIG`, then `DSA_STATE_CONFIG`, then the
entry point's default config location. Set `gates_lock` explicitly to serialize
heavy gates across multiple plans on the same machine. Without it, the lock is
`LOCAL_ROOT/gates.lock`. Do not change policy while a plan has active attempts
or incomplete journals: finish/sync those first and coordinate upgrades on all
hosts. Config changes do not migrate existing state.

## Work lifecycle

A **chunk** is a work unit, such as a lesson, build target or release task. Its
plan entry has `id`, optional `title`, `depends_on`, and `landing_requires`.
Dependencies may be pinned speculatively during admission; both dependency
lists must be done before a landed decision. The plan manifest contains no
host or model policy.

The authority issues a one-use **admission** for a build or repair on a named
host. A fresh attempt UUID claims the chunk and reserves a global slot. The
returned **lease** fences all later work: heartbeat renews only that attempt's
live identity. Each build/review/repair worker uses a fresh git worktree and
immutable brief. Review uses no build slot. Repair requires fresh admission.
Workers receive `MSTATE_RUN_DIR`, the local run artifact directory, in their
environment; `DSA_STATE_RUN_DIR` remains an equivalent compatibility alias.
A finite supervisor and independent watchdog stop descendants before the safe
deadline when renewal fails. Reports, process exit proof and checksummed
artifacts travel through a retryable outbox.

An expired attempt without verified stop proof enters **quarantine**. Time
alone does not prove a worker stopped, so its slot stays reserved. `stop` or
lead `recover` records qualified stop evidence before takeover. Reboot/clock
changes require `reconcile-clock` after all attempts have verified stop proof.
`doctor` lists incomplete requests; retry their original UUID and identical
payload before using explicit evidence-backed recovery.

`status` and `doctor` acquire the authority lock and may create the root and
coordination directories plus an empty `coord/operations.lock` file before a
plan is initialized. They do not initialize a plan; use an explicit scratch
config when probing an unused installation.

The **landing queue** accepts immutable submissions bound to an exact commit,
branch tip, producing brief, dependencies, successful gates and configured
review verdicts. Core proof files remain required: `brief.md`, `launch.sh`,
`run.json`, `run.log`, `result.md`, `exit.json`, plus the configured gate file.
Projects can require additional artifact kinds. Review records retain identity
fields `run_id`, `seat`, `company`; commit and verdict field names are configured.
Submissions reserve the chunk after releasing its worker lease. Lead decisions
use compare-and-set revisions: pending, held, rejected, landed. The lead checks
reports and performs actual integration separately.

Before completion, each run deposits reusable scripts/harnesses in
`agent_work/scripts/` (with index entries), friction in `agent_work/pain-points/`,
and insights in `agent_work/kb/`. Follow the attribution and evidence rules in
[the workbench protocol](../agent_work/README.md). These changes belong in the
worker's own claimed worktree and branch, alongside the project change; mstate
does not commit them or write into another worker's checkout.

For every run, upload the configured deposit evidence file. A deposit record is:

```json
{"deposits": ["agent_work/scripts/check.sh", "agent_work/kb/data/lesson.md"]}
```

Paths must name committed regular files under scripts, pain-points or kb at
the exact submitted head. If nothing warrants a deposit, explicitly explain:

```json
{"deposits": [], "no_deposit": "Reviewed existing behavior; no reusable findings or friction."}
```

An empty or missing explanation fails enqueue. The evidence travels in the
checksummed run artifact bundle, bound to the run's identity and commit. With
the policy enabled, every registered run must be included in the submission.
These records attest the worker's assessment; mstate checks paths and committed
files, not the quality or completeness of the prose. Disable the requirement
with `required: false`. Configs lacking `evidence.agent_work`, including legacy
unversioned configs, retain their previous completion policy; new example
configs explicitly turn it on. This change does not update any live config.
The protocol's independence from application builds still holds: this is a
coordination completion gate, not a project build dependency.

The [Go conversion plan](../docs/mstate-go-conversion-plan.md) describes the
planned replacement of this Python exception; no conversion has begun.

The [command and recovery reference](../dsa-state/README.md#commands) applies
with `mstate` in place of `dsa-state`. Its model names and gate schemas describe
only the DSA example. `mstate --help` lists the complete CLI. Readable exports
under `ROOT/exports/current/` include BOARD.md, QUEUE.md, events and status;
worker caches show age and never grant permission.

## Safety rules

- Exactly one host owns authority operations and the live SQLite database.
  Workers use SSH RPC. Never copy the live DB, WAL or SHM files between hosts.
- Keep each plan in a separate root. Never bypass the wrapper with direct
  sstate mutations for an active mstate plan.
- The tool never merges, fetches or pushes. A landed decision records independently
  verified git evidence; it does not perform publication.
- Uploads allow only configured plain filenames, regular files and correct
  checksums, with a 64 MiB limit per file. Sanitize logs before upload. Interrupted
  uploads and stale holders cannot produce eligible landing evidence.
- Jobs owned by external daemons need their own verified cancellation arrangement.
  Killing a client process does not prove that its external job stopped.

## DSA compatibility and validation

[The DSA instance guide](examples/dsa-ch456/README.md) lists the preserved policy
and original installation commands. Existing legacy configs are expanded from
that JSON instance, including custom root/TTL/repository overrides. Unversioned
configs retain the original three-slot ceiling; complete versioned configs use their explicit
capacity. The authority SSH destination is now configured rather than pinned
in code, so trusted operators may intentionally configure another destination.
Tilde paths for legacy known-hosts files continue to expand under the local
user. New versioned configs are complete: they do not inherit DSA model or host policy.

Run from the repository root:

```sh
PYTHONDONTWRITEBYTECODE=1 SSTATE=/path/to/sstate python3 -m unittest discover -s dsa-state/tests -v
```

A standalone `mstate.py --help` and a complete versioned generic config do not
need the DSA instance file. Compatibility configuration is loaded only when an
unversioned config, legacy Python test attribute, or isolated test endpoint uses it.

The original suite exercises compatibility, fencing, process cleanup, crash
recovery, artifact integrity and landing evidence. `test_generalize.py` initializes
Atlas from the template, claims and heartbeats on its worker, registers separate
build/review runs, uploads its extra required artifact and enqueues with its
custom verdict fields. It also checks multiple workers, a five-slot cap and
installation in a temporary home. All state is synthetic.

The existing `dsa-state/tests/two_hosts.py` harness targets installed DSA-compatible
copies and its fixed isolated test endpoint. Running it requires deployment of
those exact copies and pinned two-host SSH; local tests do not imply a real-host
acceptance run. No live-pipeline adoption is included in this generalization.
