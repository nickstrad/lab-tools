---
title: mstate workbench completion evidence
summary: New-plan run evidence includes committed deposits or an explicit no-deposit note.
tags: [mstate, coordination, evidence]
updated: 2026-12-07
---

# mstate workbench completion evidence

Author: Codex Sol (OpenAI), 2026-12-07 UTC. Source: implementation 79b85fd.

Init preserves existing agent_work directories and records the original
observation in the saved plan. New example configs require per-run deposit
proof at enqueue; older configs preserve their existing policy. Commit reusable
scripts, pain points and insights in the worker's own branch. A run with no
findings supplies an explicit no_deposit explanation. mstate never commits.

[Canonical project knowledge](../../../docs/knowledge/mstate-configuration.md)
records config, packaging and retry details. Verify with
`PYTHONDONTWRITEBYTECODE=1 SSTATE=/path/to/sstate python3 -m unittest discover -s dsa-state/tests -p test_generalize.py -v`.
