# Shared-state wrapper invariants

Codex Sol, 2026-12-06. Source: [dsa-state](../../dsa-state/README.md),
its executable and regression suite. The shared implementation now lives in
[mstate](../../mstate/README.md); see [configuration and reuse](mstate-configuration.md).
Model pairing below describes the DSA instance. Build spec and test evidence:
`/root/runs/dsa-ch456/shared-state-design.md` and
`/root/runs/dsa-ch456/shared-state-build.result.md`.

- sstate owns SQLite and its transactional lease/event invariants; the wrapper
  does not write SQL. A fresh actor per attempt plus expected lease ID fences
  late work. Never copy a live database/WAL as coordination authority.
- A lease expiring is not proof that a remote worker stopped. Uncertain work
  retains quarantine and its build/repair reservation until verified stop
  evidence. Reviews do not consume the global build/repair budget.
- Live-lease validation cannot simply be repeated after a crash. An applied
  journal finishes from its saved response; an expired prepared heartbeat ends
  as a conflict. A durable enqueue reservation can repair status with a separate
  lead reconciliation actor, without renewing the old worker. Completed
  receipts live outside the unfinished-request scan; log tails are digests in
  archived snapshot receipts.
- Unresolved work isolates its chunk. Reads expose unfinished request IDs and
  other chunks continue. Lead resolution requires recorded stop evidence and
  creates an explicit aborted receipt/tombstone; it cannot erase a landed
  decision or invent successful work.
- Each worker phase gets a fresh worktree. The chain capability may cross hosts
  for review without a second chunk claim. Final evidence binds the actual
  brief bytes, phase, host, run ID, base/head/dependency SHAs, seat/company,
  successful gates, and complete descendant exit. Opus model aliases still
  require Fable review. Queueing requires an observed exit for every registered
  worker and marks the attempt stopped. Offline retries deliver run-exit observations before stop intents, irrespective of random UUID order; failed exit acknowledgement prevents an early stop attempt from becoming a permanent rejection receipt.
- A process group is insufficient: coding CLIs and gates can start new
  sessions. The finite watchdog is a Linux subreaper and repeatedly walks,
  terminates and reaps its entire descendant tree. TERM dispositions are reset
  in the worker. Killing the watchdog without exit evidence stays conservative.
  External daemon-owned work requires a separately verified cancellation and
  stop-evidence arrangement before that launcher is admitted.
- Two-host tests use a second fixed stdin endpoint and generated `/tmp` roots.
  Never test by redirecting the production authority config. Both winner paths,
  a real lab partition, interrupted scp and SSH retries are exercised; production
  plans and the pipeline are not adopted by installation.

Reusable validation lives under `dsa-state/tests/` and is indexed in
[the script index](../../agent_work/scripts/README.md). The deployment/protocol
adoption remains a separate owner gate. No project state is mirrored into the
VM knowledge-store CLI.

Arbitration additions (Astra, 2026-12-06; implementation `42c67e4`):

- An error from an external transaction is not proof that no effect happened.
  Keep transient failures retryable under their original UUID. Record file
  intent before writes, and retain uncertainty if a later audit fails. A
  promoted upload's retry must finish its audit, not merely find the final
  directory. Regression tests use a real sstate subprocess shim to fail notes
  before and after commit and after file effects.
- Unrelated requests can interleave between recovery attempts. A note's actor
  alone cannot identify its effect: match type, plan, chunk and exact text,
  including the request ID and evidence. Otherwise a different lead note can
  silently substitute for the intended audit.
- Clock reconciliation needs a path even when no attempt has ever existed.
  Lead `reconcile-clock --reason TEXT` requires all attempts stopped and no
  other pending journal, then audits the baseline change. Freeze the sampled
  baseline in the journal: replay must not bless a later reboot or clock jump.
  `recover` records stop evidence but does not implicitly reset the clock.
- A partially registered worker is not authorized to launch after lease loss.
  Replay of an incomplete run-begin checks the live lease again; an expired
  registration remains fenced for explicit stop-backed resolution. Applied
  receipts still finish from stored responses; the supervisor independently
  uses its fresh heartbeat's send-time safe deadline before launching.

Final arbitration evidence and exact commands:
`/root/runs/dsa-ch456/shared-state-arbitration.result.md`. These findings do not
approve installation, protocol adoption or daemon-owned job launchers.

Local stop followup (2026-12-06):

- Exit evidence publication is also a retry boundary. Persist the watchdog's
  exact run-exit request UUID/payload before making final exit.json visible;
  otherwise a stop caller can observe genuine local cleanup before an outbox
  record exists. Local stop must replay that bound observation before chain
  stop, even when the supervisor is dead or blocked. Preserve both intents on
  authority failure; do not loosen the authority's all-runs-exited check.
  The CLI regression kills only a synthetic supervisor, pauses watchdog outbox
  publication, and fails the authority note subprocess to verify recovery.
  Older runs lacking the durable request require the original outbox intent
  or explicit evidence/recovery after reconciliation.

Followup evidence: `/root/runs/dsa-ch456/shared-state-stop.result.md`.
No separate reusable script was needed; the regression belongs in the existing
indexed Python suite.

Terminal rejection followup (2026-12-06; implementation `a698625`):

- Retiring a retry intent requires more than an error exit code. The authority
  marks a rejection terminal only after saving its no-effect journal receipt.
  The client checks that receipt's request ID and digest against the actual wire
  payload (including host and test session), saves the rejected request and
  response locally, then unlinks the retry intent. Transport failures, incomplete
  requests and unmarked old responses remain pending. Local and SSH transports
  preserve the same structured receipt and original sstate error detail.
- A rejected stop remains an error for its delivering call; later syncs can
  proceed without repeatedly retrying that terminal request. The retained
  rejection is evidence of refusal, never evidence of worker exit or release.
  Old successful receipts without the original bound exit intent likewise
  cannot establish an exit observation. Reconcile explicitly instead.

Validation and handoff: `/root/runs/dsa-ch456/shared-state-stop-nits.result.md`.
The existing indexed Python suite owns these regressions; no separate reusable
work script is warranted. Installation and adoption remain the parent's gates.
