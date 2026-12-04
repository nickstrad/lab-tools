# Writing the next daily lesson

The default branch of nickstrad/lab-tools is the sole durable course state. Read README.md, ROADMAP.md, this file, tools/index.md, relevant prior lessons and shared helpers. Select the first roadmap item missing its published lesson folder. Check the Central delivery date to avoid duplicates. Never assume a learner ran a published lesson. No external ledger, Google Drive, mandatory results or required homework.

At chapter boundaries offer 2–3 relevant verified target repositories once. Record the learner's choice in ROADMAP.md. If no choice arrives, retain a suitable prior target provisionally or use a small self-contained example. Preserve chapter and lesson numbers.

## Readable folder names

Use two-digit ordering prefixes plus meaningful lowercase kebab-case names. Group lessons by chapter, e.g.:

```text
lessons/
  00-orientation/
    01-host-inventory/
  01-introduction/
    01-map-one-request/
    02-elapsed-vs-cpu/
    03-host-baseline/
  02-methodologies/
    01-test-a-hypothesis/
```

Use the exact paths in ROADMAP.md; no C01-L02-style folder names. Say “Chapter 1, lesson 3 — Host baseline” in notifications, not coded IDs. Orientation is outside the 96 regular lessons. If a separate prerequisite session is necessary, use a descriptive setup folder without consuming a numbered roadmap slot.

## One folder per lesson

- lesson.md: one or two sentences of relevant prior context; one prediction/thinking question asked once; immediately walk through one bounded experiment. Explain the mechanism, commands and flags, what output to inspect, expected patterns and limits. Connect to systems, distributed systems or cloud work, with a short source-linked production example when relevant. Aim for 5–10 minutes including cleanup.
- optional.md: deeper experiments, concrete tool ideas or a blog seed for nickstrad.me. No later core lesson depends on optional work.
- Runnable code: Go for custom workloads, parsers, analyzers and reusable tools; Bash for routine commands, setup and cleanup. Give exact working directory and invocation.
- install.sh only if necessary: check missing prerequisites, preview package candidates and install only when deliberately invoked by the learner. Use existing tools or a labeled fixture when possible.

## Teach each tool

Before the first command, include a “Tools introduced” line in lesson.md linking to each new heading in tools/index.md. Include tools used inside scripts and optional exercises. Each entry explains purpose, exact relevant flags, a small copyable example, expected output and interpretation limits, and links to its first lesson. For previously introduced tools, link existing entries and extend them for meaningful new modes. Keep one entry per tool.

## Share code as needed

When a second lesson can reuse code, extract it to shared/ (Bash/fixtures) or tools/<name>/ (Go tool). Reuse appropriate lab-tools utilities. In the introducing lesson explain the extraction, show the invocation, and link its source and index entry. Preserve older entry points or update the affected lessons in the same commit. Do not overbuild scaffolding.

## Safety and publication

Keep experiments small and finite, preferably unprivileged and read-only. Use disposable owned resources and scoped cleanup. Protect SSH, Tailscale, the k3s control plane and existing application data. Never expose public listeners, stress the whole host, alter global kernel/network settings, drop caches, write raw disks, or weaken profiling restrictions. Check actual host and workload capabilities rather than assuming them. Verify the existing Collector pipeline and destination before relying on telemetry; one physical node is one failure domain. Real timings are not deterministic. Do not commit credentials, private inventory, raw output or unreviewed personal results to the public repo.

Run bounded syntax/smoke checks where feasible and distinguish test results from the learner's host. Commit the new lesson, its optional material, scripts, tools index changes and README publication entry together. Use the latest branch and normal non-forced updates. Verify paths on main before reporting publication. If a write fails, report the issue and do not advance the sequence. On retries reuse today's existing lesson. Stop after Chapter 16 lesson 6.
