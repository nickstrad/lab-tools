# Script index

- [mstate](../../mstate/README.md): project-configured multi-host coordination; installation, generic plan template and DSA compatibility instance. Synthetic regression/generalization tests: `python3 -m unittest discover -s dsa-state/tests -v`.

- [dsa-state](../../dsa-state/README.md): Python standard-library shared-state wrapper, SSH client and finite lease supervisor. Run `python3 dsa-state/tests/two_hosts.py` for isolated fictional two-machine acceptance (requires installed pinned copies and SSH; uses the fixed synthetic endpoint and never changes production config). Added by Codex Sol, 2026-12-06; build results: `/root/runs/dsa-ch456/shared-state-build.result.md`.
