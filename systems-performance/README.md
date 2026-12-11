# Systems Performance on Ubuntu

A 5–10 minute daily lab following Brendan Gregg’s *Systems Performance*, second edition. Learn the Linux mechanisms beneath applications and build reusable tools over time. Chapter 1 targets [mini-gateway](https://github.com/nickstrad/mini-gateway). These are original experiments, not reproductions of the book.

## Start here

| Lesson | Original delivery (Central) | What you’ll do |
| --- | --- | --- |
| [Orientation: Host inventory](lessons/00-orientation/01-host-inventory/lesson.md) | 2026-12-02 | Compare host CPU count with process CPU placement. |
| [Chapter 1, lesson 1: Map one request](lessons/01-introduction/01-map-one-request/lesson.md) | 2026-12-02 | Trace the gateway queue, lease and PostgreSQL socket. |
| [Chapter 1, lesson 2: Elapsed versus CPU time](lessons/01-introduction/02-elapsed-vs-cpu/lesson.md) | 2026-12-03 | Compare the same checksum workload with and without a wait. |
| [Chapter 1, lesson 3: Host baseline](lessons/01-introduction/03-host-baseline/lesson.md) | 2026-12-04 | Compare 15 seconds of ordinary host activity with a bounded checksum workload. |
| [Chapter 1, lesson 4: Operation timing](lessons/01-introduction/04-operation-timing/lesson.md) | 2026-12-05 | Time four attempts and distinguish successes, failures and timeouts. |
| [Chapter 1, lesson 5: Counters, profiles and traces](lessons/01-introduction/05-counters-profiles-traces/lesson.md) | 2026-12-06 | Compare equal-latency requests with delays in different stages. |
| [Chapter 1, lesson 6: Repeat the baseline](lessons/01-introduction/06-repeat-the-baseline/lesson.md) | 2026-12-07 | Repeat three fixed checksum pairs; compare observed timing variation. |
| [Chapter 2, lesson 1: Test a hypothesis](lessons/02-methodologies/01-test-a-hypothesis/lesson.md) | 2026-12-08 | Test competing latency explanations by shortening one synthetic stage and repeating the baseline. |
| [Chapter 2, lesson 2: USE method](lessons/02-methodologies/02-use-method/lesson.md) | 2026-12-09 | Compare pool utilization, queue wait and admission rejections for spaced and burst arrivals. |
| [Chapter 2, lesson 3: Concurrency sweep](lessons/02-methodologies/03-concurrency-sweep/lesson.md) | 2026-12-10 | Compare successful throughput, acquisition wait and latency at concurrency 1, 2 and 4 with two fixed leases. |

Migrated on December 4, 2026. Host execution is unconfirmed. Chapter 1 complete; Chapter 2 in progress (9/96 lessons published). Next: Chapter 2, lesson 4 — Latency distribution (mini-gateway provisional).

From an existing lab-tools checkout on main, run `git pull --ff-only`. Open the next lesson's `lesson.md` and follow its walkthrough. Each folder holds its runnable code and, if needed, an `install.sh`. Read `optional.md` only if you want to go deeper. The [tools index](tools/index.md) explains commands, flags and output.

The [96-lesson roadmap](ROADMAP.md) and [authoring protocol](AUTHORING.md) govern the course. Published folders and this index establish the sequence. No external ledger, Drive sync, or mandatory results. Keep personal results local.

Shared Bash helpers and fixtures grow under `shared/`; reusable Go tools grow under `tools/<name>/` when they have a real use. Follow the existing [Go coding approach](../GO-CODING-APPROACH.md) for substantial tools.
