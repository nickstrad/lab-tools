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
  configs are complete; legacy unversioned configs expand from the DSA JSON.
- Exactly one configured host has authority role. Bind worker identity in the
  fixed SSH command with `serve-stdio --peer NAME`, independently of payload
  host text. For multiple plans on one account, include each plan's config path
  in the fixed command. A forced command per SSH key provides identity binding
  under the existing trusted-operator model.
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

No separate reusable shell script was needed: the installer, config/manifest
examples and test suite are indexed in the existing script index.
