# DSA Chapters 4–6: instance 1

`config.json` expresses the policy of the reviewed dsa-state build:

| Setting | Preserved value |
| --- | --- |
| Plan / root | `dsa-ch456` / `/root/runs/dsa-ch456/shared-state` |
| Authority / worker | `vm1` / `lab` |
| Worker SSH destination | `root@100.104.41.44` |
| Lab known-hosts file | `/home/nick/.ssh/known_hosts_vm1` |
| RPC | `/root/.local/bin/dsa-state serve-stdio` (bound peer `lab`) |
| Chunk grammar | safe lowercase ASCII slug, including `4.a` |
| Global build/repair cap | 3 |
| Lease / recovery TTL / margin | 900 / 900 / 120 seconds |
| Inventory | brief, launcher, run metadata/log, result, exit, gates; optional review |
| Gates | `tested_sha`, nonempty `commands`; each has `command`, `exit_code: 0`, `log` |
| Reviews | exact `reviewed_sha`, `verdict: PASS`; Opus→Fable, otherwise different company |

All original seat aliases and companies are in the JSON. The config deliberately
omits `repository`, so enqueue fails closed until the authorized lead configures
its checkout. No live plan manifest is seeded here: adoption must supply the
reviewed current chunks and dependencies, including 4.L's extra prerequisite.
The old [fictional manifest](../../../dsa-state/examples/fictional-plan.json)
remains available for scratch experiments.

From a complete lab-tools checkout, the original flags remain supported:

```sh
python3 dsa-state/install.py --host vm1 --sstate-revision cc66134584108f800717aa3cb337b3642508e5a2
# On the lab, from the same checkout:
python3 dsa-state/install.py --host lab --sstate-revision cc66134584108f800717aa3cb337b3642508e5a2
```

Keep both `dsa-state/` and `mstate/` when copying source for the compatibility
installer. It installs the shared implementation and compatibility policy, and
preserves existing `~/.config/dsa-state/config.json` bytes. `DSA_STATE_CONFIG`
and `--config` still work. Legacy install metadata is refreshed at its old path
and the new mstate path; both identify implementation and alias hashes. The command alias chooses the original config path.
No production install, initialization or worker migration is part of this pass.
