# Reusing multi-host coordination

Source: [mstate operator guide](../../mstate/README.md),
[DSA instance](../../mstate/examples/dsa-ch456/config.json), and
[fictional Atlas instance](../../mstate/examples/new-project/config.json).
The generalization spec is `/root/briefs/dsa-shared-state-generalize-brief.md`.

- `mstate/mstate.py` is the implementation. `dsa-state` remains a compatibility
  entry point with its original CLI, config location and environment variable.
  Copying only the repository shim is insufficient: install from the complete
  mstate directory (or keep both tool directories for the compatibility installer).
- A versioned config owns host roles, authority/worker transport, plan/root,
  chunk grammar, lease/control TTLs, deadline margin, global capacity, artifact
  inventory, gate fields, review verdict fields and seat/company policy. New
  configs are complete; legacy unversioned configs expand from the DSA JSON
  and retain their original three-slot maximum. Validate all worker transports
  on the authority as well as locally, and validate regexes, evidence fields
  and pairing references before writing state.
- Exactly one configured host has authority role. Bind worker identity in the
  fixed SSH command with `serve-stdio --peer NAME`, independently of payload
  host text. For multiple plans on one account, include each plan's config path
  in the fixed command. A forced command per SSH key provides identity binding
  under the existing trusted-operator model. Implicit peer fallback is allowed
  only with exactly one configured worker; multiple workers require explicit
  peer arguments in both client commands and authority dispatch. Remote command
  argv must not contain the `--` option terminator: the CLI separates worker
  arguments there, so accepting it would defer a configuration error to dispatch.
- Load compatibility policy lazily: a complete versioned project config can
  initialize with a standalone copy of mstate even without any DSA assets.
  The installer still packages compatibility assets for the dsa-state alias.
- Each plan needs a unique root; a worker cache is never an alternate authority.
  Finish/sync active runs and incomplete journals before changing policy or
  replacing the implementation. Journal replay compares exact saved command
  arguments, so semantically equal TTL spelling changes can still diverge.
- Generality tests need a different policy, not just another plan name. Atlas
  uses task-number IDs, three worker names/five slots in the capacity probe,
  maker/checker seats, custom checks.json fields, an APPROVED decision and an
  additional metrics artifact. It initializes and runs claim/heartbeat/enqueue
  against real sstate in scratch state.

[The original coordination invariants](dsa-state-coordination.md) still apply.
The DSA-specific Opus/Fable policy is instance configuration, not a universal
mstate rule. Real-host acceptance is separate from local scratch tests; do not
report an old installed DSA harness run as proof of changed mstate transport.

Diagnostic reads (`status`, `doctor`) take the authority lock and can create
empty coordination directories on an uninitialized root. Probes must override
the authority root as well as HOME/local_root. To validate changed transport
without deploying, copy the exact source to temporary directories on both hosts
and bind a normal `serve-stdio --peer NAME` command to an explicit scratch config.
Check source hashes; exercise remote claim/retry/heartbeat, local conflict, stop
and stale rejection; remove only the generated temporary directories afterward.

No separate reusable shell script was needed: the installer, config/manifest
examples and test suite are indexed in the existing script index.
