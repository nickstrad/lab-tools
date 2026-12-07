# Script index

- [mstate](../../mstate/README.md): project-configured multi-host coordination; installation, generic plan template and DSA compatibility instance. Synthetic regression/generalization tests: `python3 -m unittest discover -s dsa-state/tests -v`.

- [dsa-state](../../dsa-state/README.md): Python standard-library shared-state wrapper, SSH client and finite lease supervisor. Run `python3 dsa-state/tests/two_hosts.py` for isolated fictional two-machine acceptance (requires installed pinned copies and SSH; uses the fixed synthetic endpoint and never changes production config). Added by Codex Sol, 2026-12-06; build results: `/root/runs/dsa-ch456/shared-state-build.result.md`.

- [mstate workbench regression harness](../../dsa-state/tests/test_generalize.py):
  verify init preservation/retry, installed template packaging, and enqueue
  deposit/no-deposit policy in scratch repos. Run
  `PYTHONDONTWRITEBYTECODE=1 SSTATE=/path/to/sstate python3 -m unittest discover -s dsa-state/tests -p test_generalize.py -v`.
  Last independent focused run: 22 tests PASS; final full suite: 61 PASS. Details: `/root/runs/dsa-ch456/mstate-agentwork.result.md`.
  Updated by Codex Sol (OpenAI), 2026-12-07 UTC. The existing harness is reused;
  no separate one-off script was needed.
