# Current state

Goal: add the general Browser Use Cloud v4 CLI and standing Go coding guide.
Spec: `/root/briefs/bu-cloud-tool-brief.md`.
Status: one authorized repair round complete on `bu-cloud-repair`; awaiting fresh confirm review and coordinator-owned live smoke.

Done:
- Baseline `f419cc3` contains published pplx-search.
- Build `d85cbd2` added bu-cloud and GO-CODING-APPROACH.md; handoff `695a40d`.
- Independent cross-family review: `/root/runs/bu-cloud-tool/review.md`, verdict NITS.
- Repair commit `f14abd0` addresses required findings 1–3: bounded post-cancel browser settling with terminal confirmation and two inactive observations separated by the poll interval; terminal JSON survives cleanup errors with diagnostic/exit 1; known terminal runs skip cancellation but stop owned browsers; malformed create/start adapter tests retain IDs and CLI/executable fake-HTTP tests prove failed start PATCH stop.
- README documents the production 2-second grace, fresh 60-second cleanup budget, delayed-provisioning limitation and output/exit semantics. Go guide remains consistent.
- Optional finding 4: documented second SIGINT remains captured during cleanup. Finding 5 (additional output/error fields) deferred as outside this repair. Finding 6 (stale state) corrected here.

In progress: fresh confirm review, owned by coordinator. No additional repair round dispatched.
Next:
1. Coordinator dispatches fresh confirm review against the repair commit and prior NITS.
2. After passing review, coordinator performs authorized live list + trivial timed run and verifies/stops only smoke-owned browsers.
3. Coordinator owns landing, pushing and final summary; none performed by repair agent.

Open decisions/blockers: no offline implementation blocker. Bounded observations cannot prevent arbitrarily delayed provisioning. Lost creation responses may omit cleanup IDs. Live smoke remains pending.
Resume: `/root/Software/lab-tools-bu-cloud-repair`, branch `bu-cloud-repair`; inspect git log/status. Reports: `/root/runs/bu-cloud-tool/{sol-result,review,repair-result}.md`. No background run. Do not source keys, make live calls, delegate, merge or push in this repair seat.
Validation: required module tests, race tests, vet, CGO-disabled linux/amd64 and darwin/arm64 builds to /tmp, and git diff --check all pass, including terminal-confirmation expiration tests. Every Go check explicitly unsets BROWSER_USE_API_KEY. No live smoke performed.
Knowledge/scripts assessment: README, guide and tests capture these project findings; no separate docs/knowledge or work-scripts addition warranted, and no durable VM finding for kb.
