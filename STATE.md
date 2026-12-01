# Current state

Goal: provide portable Go tools following the layered pplx-search pattern.
Spec: Nick's 2026-12-01 bu-cloud brief; /root/briefs/bu-cloud-tool-brief.md.
Status: bu-cloud and the Go guide are published on main after independent PASS and live smoke PASS.

Done:
- Existing pplx-search publication: baseline f419cc3; evidence /root/runs/labtools-pplx-report.md.
- d85cbd2 added bu-cloud, its own Go module, domain/provider/service/CLI layers, per-layer tests, README, and root GO-CODING-APPROACH.md with README pointer.
- f14abd0 repaired cancellation settling, preserved terminal JSON on cleanup failure, and added malformed-response/late-browser regression tests.
- Fresh cross-family Claude Sonnet confirmation PASS at 6dc9776. Report: /root/runs/bu-cloud-tool/confirm.md; initial review and repair reports are in the same directory.
- Offline tests, race tests, vet, whitespace checks, and CGO-disabled Linux amd64/macOS arm64 builds passed independently.
- Live smoke 2026-12-01: browsers list succeeded; run 608eebac-6fda-41fc-acc5-56ec1636ac3e completed with model bu-ultrafast and result "Example Domain" under a 90-second local deadline.
- Smoke browser 30a9cb75-47d5-46c8-97dc-66e07887ff95 confirmed stopped; active browsers before/after: 0/0. Read-only key-gated TestLiveList passed. Evidence: /root/runs/bu-cloud-tool/smoke.json. Key sourced privately, never recorded.

In progress: none.
Next: no implementation work planned. Final publication SHA and verification are recorded in /root/runs/bu-cloud-tool/summary.md.
Open decisions/blockers: none.
Resume: /root/Software/lab-tools, branch main. Builder, repair and both review runs exited 0; no background build/review remains. Exit files/reports are under /root/runs/bu-cloud-tool. Check git status --short and compare git rev-parse HEAD with git ls-remote origin main. If final state publication was interrupted, push this reviewed main and refresh the report.

Limits: current v4 has no maxSteps or server run-timeout field; --max-steps is rejected with guidance to --timeout. Run cleanup uses an independent 60-second deadline, explicit cancellation when needed, and billing-ending browser stop. Lost create responses, process death, network outages, or arbitrarily delayed server provisioning can prevent complete cleanup; the tool reports uncertainty/failure. Browser start transfers stop responsibility to the caller. The default model/search budget is $25, separate from browser charges.

Knowledge/scripts assessment: GO-CODING-APPROACH.md, the tool README and regression tests capture the durable project findings. No separate knowledge or scripts addition needed. The guide is at repo root; each tool has its own module and documented differences.
