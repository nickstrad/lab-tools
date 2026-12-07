# dsa-state

Compatibility entry point for [mstate](../mstate/README.md). The implementation
now lives in `mstate/mstate.py`; DSA host, capacity and evidence policy lives in
[the DSA instance config](../mstate/examples/dsa-ch456/config.json). This page
retains the DSA command/evidence reference. New projects start with mstate.

Codex Sol, 2026-12-06. Standard-library Python wrapper around the existing
[sstate](../sstate/README.md). One vm-1 authority owns leases, journals,
admissions, artifacts and the landing queue. Lab clients use strict SSH to a
fixed command, `/root/.local/bin/dsa-state serve-stdio`, with JSON on stdin.
No command merges, pushes, edits chapter status, or adopts existing workers.
Installation leaves the production plan uninitialized. Adoption and protocol
changes remain Nick's separate gate.

Requires Linux, Python 3.10+, `/proc`, `CLOCK_BOOTTIME`, SSH/scp, git, and sstate
on the authority. The finite watchdog requires Linux `PR_SET_CHILD_SUBREAPER`. It tracks and reaps the full descendant tree, including double-forks and new sessions, rather than trusting process-group emptiness alone.
Go 1.26+ builds sstate. The tested repository revision is
`cc66134584108f800717aa3cb337b3642508e5a2` (last sstate change
`61804dc7fa9b5ccf9f2e1dc64727058622d17b6d`). The wrapper never writes SQL.

## Installation and configuration

From this directory on vm-1:

```sh
(cd ../sstate && go build -o /root/.local/bin/sstate ./cmd/sstate)
python3 install.py --host vm1 --sstate-revision cc66134584108f800717aa3cb337b3642508e5a2
```

Copy both `dsa-state/` and `mstate/` (including examples) to the lab and run
the installer with `--host lab` and the same revision. It installs under
`~/.local/bin`, records the wrapper SHA256 and sstate revision under
`~/.local/share/mstate/install.json`, and creates a config only if absent.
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
| `run C --attempt UUID --lease ID --phase PHASE --run-id ID --brief ID [--seat SEAT --company COMPANY] [--admission UUID] -- ARGV...` | Finite worker supervisor. Review needs no slot; repair after review needs a fresh admission. |
| `gate -- ARGV...` | Serialize a heavy gate locally using `~/runs/dsa-ch456/gates.lock` (preserved by the DSA instance config) or config `gates_lock`. Invoke from supervised workers; descendants remain in their group. |
| `snapshot --run-id ID` | Immutable monotone local and authority observation, bounded log tail. An observation is never proof of liveness. |
| `upload --run-id ID --manifest FILE` | Retryable outbox, allowlisted scp, hash validation, atomic final promotion. Producer must sanitize first. |
| `enqueue C --attempt UUID --lease ID --request FILE` | Exact-commit gates/review, branch-tip and live-holder checks; reserve landing and release the lease. |
| `decide C --attempt UUID --expected-revision N --state STATE --reason TEXT [--next-owner OWNER] [--merge SHA --verification FILE]` | Lead compare-and-set disposition. Rejection needs next owner; landed needs origin/main evidence and landed dependencies. |
| `stop C --attempt UUID --reason TEXT [--evidence FILE]` | Kill/verify local qualified worker group before release; otherwise require explicit stop evidence. |
| `recover C --attempt UUID --evidence FILE --reason TEXT` | Lead records verified stop/poweroff evidence. Never impersonates old holder. Takeover still waits for old lease expiry. |
| `reconcile-clock --reason TEXT` | Lead audits a new clock baseline only when every attempt is stopped and no other request is incomplete. Also handles a fresh authority with no attempts. |
| `note --chunk C --text TEXT` | Host-attributed sstate note; coarse quota notes only. |
| `status [--cached]`, `events --after N`, `queue` | Authority reads, or explicitly aged read-only cache. |
| `sync` | Retry outbox, cache status/events/briefs and readable board/queue. |
| `export`, `doctor` | Lead atomic export generation / inspect incomplete journals, stale attempts and clock/reboot uncertainty. |

The supervisor checks a separate git worktree, attempt suffix in its branch,
brief chunk/phase, pinned base and dependencies, and matching authority scope
before launch. Each build, review and repair uses a fresh worktree; reviews may run on the other host using the same chain lease capability, without acquiring a second claim. Use `--seat` and `--company` to record the producing seat; both are bound to the queue's structured review evidence. TTL defaults to 900 seconds, renewal to 60 seconds, safe margin
to 120 seconds. Deadline is computed using suspend-aware BOOTTIME at **send**,
never receive time. Late replies cannot extend an elapsed deadline. On RPC
failure it stops shared writes and new launches; the independent finite
watchdog kills and reaps TERM-resistant descendants, including those in new sessions, by the safe deadline, even if the
supervisor dies. Workers and gates must remain descendants of the watchdog. Session/group changes are supported. Work submitted to an external daemon needs an explicit cancellation and stop-evidence arrangement; killing its client cannot prove daemon-owned work stopped. Do not admit an external-daemon launcher without verifying that arrangement. This tool does not adopt daemon-owned jobs.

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
reconciles group exit and slot release. Outbox retries deliver observed exits before stop/release requests, independently of UUID ordering; a failed exit receipt keeps its stop intent pending. A restarted `run` with the same run ID
starts stopped and refuses adoption. Existing worker adoption is deliberately
absent. No process is killed using a remote PID. Locally, explicit stop checks
boot ID, watchdog PID start time and cwd, then asks the watchdog to stop its entire descendant tree and requires its exit evidence. An absent watchdog without verified exit evidence stays quarantined. Local stop replays the watchdog’s exact persisted run-exit UUID before requesting chain release, even if the supervisor died or the watchdog has not yet queued its outbox record. Both intents survive transport or uncertain authority failure for `sync`. Proven terminal rejections are retained as inspectable `outbox/<request-id>/receipt.json` records with the bound request and authority response; their retry intent is removed. The delivering call still reports the rejection, but later syncs are not poisoned. Exit codes alone never authorize removal. Blank stop/recover reasons are rejected before local process inspection or persistence. Before upgrading older versions, finish and sync in-flight runs. A legacy run without `exit-request.json` needs its original exit intent still in the outbox for implicit local stop. Old success receipts do not contain the bound request and cannot supply that proof: if the intent was already acknowledged, use explicit matching stop evidence after confirming the authority recorded every run exit, or explicit recovery after reconciliation. No exit observation is synthesized from a success receipt.

Expired attempts without stop evidence are quarantined and still count against
the budget. Recover accepts evidence JSON
`{kind:"group-empty"|"host-powered-off",verified:true,attempt,host,observed_at,detail}`.
This is a trusted lead attestation, not an automatic remote death inference.
Only actual observed exit frees a slot. Enqueue checks that every registered worker has exited, then marks the attempt stopped; rejection can permit a fresh admitted attempt without fabricated recovery evidence. Landed and rejected decisions are terminal. At most three build/repair reservations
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
company. Full model aliases such as `claude-opus-5-5` normalize to their seat family. Canonical companies are `anthropic`, `openai`, `meta` (Wonder Full), and `google`; unknown seats may archive output but cannot queue. The lead still reads reports and performs its standing merged-tree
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
request journals. Completed requests are archived under `coord/receipts/` for direct UUID lookup; only incomplete requests enter the recovery scan. Archived snapshot receipts keep the payload digest rather than log-tail bytes. Reads remain available with an explicit incomplete-request list; uncertain work blocks its affected chunk, while unrelated heartbeats and mutations continue. An applied journal completes from its stored response even after lease expiry. Each sstate transaction records its preceding event watermark;
after a lost response the handler inspects serialized events before repeating.
Files are durably replaced through one path-validation helper. This is a
recoverable sequence across files and sstate, not a multi-system SQL transaction.
Transient failures retain retryable journals under the same UUID. File-effect intent is recorded before writes, so a failed audit note cannot erase a promoted upload or worker registration from recovery. Upload retries finish the audit even when the final directory already exists; note replay matches its exact text, plan and chunk. An incomplete run registration must still have a live lease before it can authorize launch.
Uncertain replay fails closed with request ID; `doctor` lists recovery context.
Run `status` or retry the identical request to reconcile before further writes on its affected chunk. A reserved enqueue can reconcile an expired worker lease using a separately journaled lead status-repair actor; it never renews the old attempt or launches work.
For an attempt-scoped unresolved operation, the lead can use `doctor --resolve UUID --evidence FILE --reason TEXT` after independently verifying all worker groups stopped. It records an audit note, tombstones the old attempt, clears its observed slot, rejects any partial queue reservation and archives an explicit aborted response. It never impersonates the old holder, renews its lease, or aborts a landed decision/initialization. Takeover still waits for lease expiry. Do not delete an uncertain journal or fabricate a success. Reboot/clock changes
require reconciliation of active attempts; stop evidence clears quarantine. After verifying all attempts stopped, run `reconcile-clock --reason TEXT` to record the new baseline. With no attempts, run it directly. `recover` no longer resets the clock implicitly. Replaying an old reconciliation cannot bless a later reboot or clock jump.
Exports publish a whole generation through an atomic `exports/current` symlink.
An export failure is visible and does not undo a prior claim.

## Validation

```sh
python3 -m unittest discover -s dsa-state/tests -v
python3 dsa-state/tests/two_hosts.py
(cd sstate && go test ./... && go test -race ./... && go vet ./...)
(cd sstate && SSTATE=/root/.local/bin/sstate sh examples/quickstart.sh)
```

The two-host harness uses a second **fixed** command,
`/root/.local/bin/dsa-state serve-test-stdio`, with a validated session UUID.
That handler always uses `/tmp/dsa-state-tests/UUID/authority`, plan `fictional`,
and the pinned sstate binary. It never opens or changes the installed production
config/root, ignores any supplied host identity, and cannot perform lead
operations remotely. The harness alternates arrival offsets to exercise both
host winners, retries lost-response UUIDs through the actual lab SSH client,
stops a real harmless lab worker during a client-only partition, tests a killed
rate-limited scp and its retry, and cleans its scratch roots on both hosts.
The unit/integration suite itself uses scratch roots and harmless processes;
run it on both hosts with `SSTATE` pointing to the pinned local test binary.
Exact results, gaps and commands are recorded
in `/root/runs/dsa-ch456/shared-state-build.result.md`.
