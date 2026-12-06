# dsa-state

Codex Sol, 2026-12-06. Standard-library Python wrapper around the existing
[sstate](../sstate/README.md). One vm-1 authority owns leases, journals,
admissions, artifacts and the landing queue. Lab clients use strict SSH to a
fixed command, `/root/.local/bin/dsa-state serve-stdio`, with JSON on stdin.
No command merges, pushes, edits chapter status, or adopts existing workers.
Installation leaves the production plan uninitialized. Adoption and protocol
changes remain Nick's separate gate.

Requires Linux, Python 3.10+, `/proc`, `CLOCK_BOOTTIME`, SSH/scp, git, and sstate
on the authority. The finite watchdog requires Linux `PR_SET_CHILD_SUBREAPER`.
Go 1.26+ builds sstate. The tested repository revision is
`cc66134584108f800717aa3cb337b3642508e5a2` (last sstate change
`61804dc7fa9b5ccf9f2e1dc64727058622d17b6d`). The wrapper never writes SQL.

## Installation and configuration

From this directory on vm-1:

```sh
(cd ../sstate && go build -o /root/.local/bin/sstate ./cmd/sstate)
python3 install.py --host vm1 --sstate-revision cc66134584108f800717aa3cb337b3642508e5a2
```

Copy `dsa-state.py` and `install.py` into a scratch directory on the lab and run
the installer with `--host lab` and the same revision. It installs under
`~/.local/bin`, records the wrapper SHA256 and sstate revision under
`~/.local/share/dsa-state/install.json`, and creates a config only if absent.
It does not create the authority root or seed any plan.

Config: `~/.config/dsa-state/config.json`; override with `--config FILE` or
`DSA_STATE_CONFIG`. The authority config contains `host: "vm1"`, absolute
`root`, `sstate`, `sstate_revision`, optional `plan` (default `dsa-ch456`), and
`local_root`. Set `repository` to the lead's existing git checkout before queue
submission; the tool checks local branch refs but never fetches, merges or
pushes. The lead must fetch/verify through its normal git workflow first.
The default config omits `repository` so enqueue fails closed until configured.

The lab config contains `host: "lab"`, the same authority `root`, its own
`local_root`, `destination: "root@100.104.41.44"` and
`known_hosts: "/home/nick/.ssh/known_hosts_vm1"`. SSH uses BatchMode,
StrictHostKeyChecking, ConnectTimeout=10 and a 30-second RPC deadline. No user
text is interpolated into the remote command. scp destinations contain only
fixed roots and validated generated UUIDs and allowlisted filenames.

Root credentials are trusted operators, not a hostile multi-tenant boundary.
Lead operations are rejected by the normal lab CLI and authority handler.
Do not bypass the wrapper with direct sstate mutations for this plan.

## Commands

Every command accepts `--json`; shared flags can occur anywhere before `--`.
Human output is pretty JSON with UTC and age fields. Errors are JSON and exit
1 (validation/runtime), 2 (usage), 3 (conflict/stale lease), 4 (authority
unavailable) or 5 (incomplete evidence/recovery). sstate errors retain their
structured details. All mutations accept `--request-id UUID`; the client
persists an automatic UUID and payload under `client-requests/` before sending.
Retry lost responses with that UUID and identical inputs. Different payloads
under one UUID are rejected.

| Command | Use |
| --- | --- |
| `init --plan-file FILE` | Lead creates a **fresh** root from JSON `{plan,chunks:[{id,title?,depends_on?,landing_requires?}]}`. No imports or overwrite. |
| `brief put --id ID --file FILE --manifest FILE` | Lead publishes immutable bytes. Manifest: `sha256,chunk,phase,base_sha,dependencies` (full SHAs). |
| `brief get ID` | Verify and cache immutable brief bytes and manifest. |
| `admit --chunk C --phase build\|repair --host H --deps FILE` | Lead issues one-use admission; deps JSON is `{chunk:full_sha}`. ID is returned request UUID. |
| `claim C --attempt UUID --admission UUID --scope PATH` | Fresh identity, chain lease and conservative build/repair slot reservation. Absolute scope must be the worker's own worktree. |
| `heartbeat C --attempt UUID --lease ID` | Renew matching live lease only. An expired identity cannot claim again. |
| `run C --attempt UUID --lease ID --phase PHASE --run-id ID --brief ID [--seat SEAT] [--admission UUID] -- ARGV...` | Finite worker supervisor. Review needs no slot; repair after review needs a fresh admission. |
| `gate -- ARGV...` | Serialize a heavy gate locally using `~/runs/dsa-ch456/gates.lock` or config `gates_lock`. Invoke from supervised workers; descendants remain in their group. |
| `snapshot --run-id ID` | Immutable monotone local and authority observation, bounded log tail. An observation is never proof of liveness. |
| `upload --run-id ID --manifest FILE` | Retryable outbox, allowlisted scp, hash validation, atomic final promotion. Producer must sanitize first. |
| `enqueue C --attempt UUID --lease ID --request FILE` | Exact-commit gates/review, branch-tip and live-holder checks; reserve landing and release the lease. |
| `decide C --attempt UUID --expected-revision N --state STATE --reason TEXT [--next-owner OWNER] [--merge SHA --verification FILE]` | Lead compare-and-set disposition. Rejection needs next owner; landed needs origin/main evidence and landed dependencies. |
| `stop C --attempt UUID --reason TEXT [--evidence FILE]` | Kill/verify local qualified worker group before release; otherwise require explicit stop evidence. |
| `recover C --attempt UUID --evidence FILE --reason TEXT` | Lead records verified stop/poweroff evidence. Never impersonates old holder. Takeover still waits for old lease expiry. |
| `note --chunk C --text TEXT` | Host-attributed sstate note; coarse quota notes only. |
| `status [--cached]`, `events --after N`, `queue` | Authority reads, or explicitly aged read-only cache. |
| `sync` | Retry outbox, cache status/events/briefs and readable board/queue. |
| `export`, `doctor` | Lead atomic export generation / inspect incomplete journals, stale attempts and clock/reboot uncertainty. |

The supervisor checks a separate git worktree, attempt suffix in its branch,
brief chunk/phase, pinned base and dependencies, and matching authority scope
before launch. TTL defaults to 900 seconds, renewal to 60 seconds, safe margin
to 120 seconds. Deadline is computed using suspend-aware BOOTTIME at **send**,
never receive time. Late replies cannot extend an elapsed deadline. On RPC
failure it stops shared writes and new launches; the independent finite
watchdog kills TERM-resistant descendants by the safe deadline, even if the
supervisor dies. Workers must stay in their supervised group. Deliberately
escaping supervision is outside the trusted-worker protocol.

Workers receive `DSA_STATE_RUN_DIR` for their reports and gates. The watchdog
writes `run.log`, exact brief, sanitized-by-construction launcher, run metadata,
and exit metadata; it creates an explicitly incomplete fallback report/gate
record when the worker omits them. Fallbacks cannot satisfy queue checks.
The final head is observed after the worker exits. Write gates as
`{tested_sha,commands:[{command,exit_code,log}]}` and a nonempty `result.md`.
Do not pass credentials in argv or print them in logs. Before upload, inspect
and sanitize all allowlisted files; the tool does not promise universal secret
recognition. A deliberate `DSA_FIXTURE_SECRET_` marker is refused by validation.

Watchdog stop receipts survive in the local outbox. `sync` after reconnection
reconciles group exit and slot release. A restarted `run` with the same run ID
starts stopped and refuses adoption. Existing worker adoption is deliberately
absent. No process is killed using a remote PID. Locally, explicit stop checks
boot ID, PID start time and cwd before acting on a live leader; group membership
is inspected even if the leader has exited.

Expired attempts without stop evidence are quarantined and still count against
the budget. Recover accepts evidence JSON
`{kind:"group-empty"|"host-powered-off",verified:true,attempt,host,observed_at,detail}`.
This is a trusted lead attestation, not an automatic remote death inference.
Only actual observed exit frees a slot. At most three build/repair reservations
exist globally; reducing config `slot_cap` can lower the cap to two. Claims
reserve conservatively before actual launch. Reviews consume no slot.

## Evidence, queue and recovery

Final inventory: `{schema:1,files:{name:{bytes,sha256}}}`. Required files:
`brief.md`, `launch.sh`, `run.json`, `run.log`, `result.md`, `exit.json`,
`gates.json`. Review runs also carry `review.json`. Symlinks, directories,
devices, traversal, unexpected names, changed duplicates and checksum failures
are rejected. Maximum artifact size is 64 MiB per file. There is no recursive
home/run-root copy. Interrupted transfers stay under `incoming/`; only a fully
validated inventory can be renamed into `runs/HOST/ATTEMPT/RUN/final/`.
Final trees and `(run,seq)` snapshots are immutable; corrections use new run IDs.
Expired holders may archive evidence but cannot enqueue it.

Queue JSON fields: `schema:1, chunk, attempt, lease, actor, host, branch,
head_sha, base_sha, dependencies, brief_id, brief_sha256, builder_seat,
builder_company, artifacts, reviews`. Each artifact has
`{host,attempt,run_id,manifest_sha256}`; each review has
`{run_id,seat,company,verdict,reviewed_sha}` and exactly matches that run's
`review.json`. Only exact-SHA PASS evidence is eligible. Resolve NITS through a
PASS confirmation first. Opus requires Fable; other builders require a different
company. The lead still reads reports and performs its standing merged-tree
checks. Structured metadata is producer evidence, not a substitute for review.

Queue decisions are pending, held, rejected or landed. Every revision records
previous revision, actor, time, reason and an audit note. A reservation prevents
new claims after enqueue releases the lease. Changed code needs new evidence.
Landed requires full merge SHA and verification JSON
`{origin_main_sha,verified_at,evidence}`; the tool checks local origin/main and
submitted-head ancestry. The lead independently verifies the actual remote.
Both ordinary `depends_on` and explicit `landing_requires` block landing until
done, while admissions may pin speculative dependency SHAs before landing.
Future adoption must put 4.L's approved extra prerequisite in `landing_requires`;
this build never reads or initializes the live DSA plan.

All shared mutations use bounded flock plus fsynced prepared/applied/done
request journals. Each sstate transaction records its preceding event watermark;
after a lost response the handler inspects serialized events before repeating.
Files are durably replaced through one path-validation helper. This is a
recoverable sequence across files and sstate, not a multi-system SQL transaction.
Uncertain replay fails closed with request ID; `doctor` lists recovery context.
Run `status` or retry the identical request to reconcile before further writes.
Do not delete an uncertain journal or fabricate a success. Reboot/clock changes
require reconciliation of active attempts; stop evidence clears quarantine.
Exports publish a whole generation through an atomic `exports/current` symlink.
An export failure is visible and does not undo a prior claim.

## Validation

```sh
python3 -m unittest discover -s dsa-state/tests -v
python3 dsa-state/tests/two_hosts.py
(cd sstate && go test ./... && go test -race ./... && go vet ./...)
(cd sstate && SSTATE=/root/.local/bin/sstate sh examples/quickstart.sh)
```

The two-host harness temporarily points the newly installed authority at a fresh
`/tmp` root, restores its config in `finally`, uses fictional chunks only, and
uses real strict SSH/scp in both directions. Do not run it during adoption or
once this authority serves live clients. The unit/integration suite itself uses
scratch roots and harmless processes; run it on both hosts with `SSTATE` pointing
to the pinned local test binary. Exact results, gaps and commands are recorded
in `/root/runs/dsa-ch456/shared-state-build.result.md`.
