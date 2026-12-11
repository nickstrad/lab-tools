# drive-sync

> Archived proposal, December 4, 2026: the [Systems Performance course](https://github.com/nickstrad/distributed-systems-algorithms/blob/main/systems-performance/README.md) now lives in distributed-systems-algorithms. No Drive sync is needed for this course. The original proposal below is retained for history.

**Status: planned, not built.** This folder holds the plan for a script that
keeps the Systems Performance Lab's Google Drive folder and
`learn/systems-performance/` in this repo in step.

- [PLAN.md](PLAN.md): the design, the script interface, build steps,
  changes needed elsewhere, and acceptance checks. Build from this.
- [OPEN-QUESTIONS.md](OPEN-QUESTIONS.md): decisions to make before or
  during the build.

## Context

The **Systems Performance Lab** is a 96-lesson curriculum that follows
Brendan Gregg's *Systems Performance*, 2nd edition. Lessons run on the
Ubuntu lab box (nickstradlab). A scheduled Claude task delivers one lesson a
day at 19:00 America/Chicago. It writes the lesson files into Google Drive
and updates a master Google Doc.

Drive folder (the lab root):
<https://drive.google.com/drive/folders/1xcg7LrY-kGWjalJZaddr7pSKpx1P08uj>
(folder ID `1xcg7LrY-kGWjalJZaddr7pSKpx1P08uj`, opened as Google account
`/u/4/`).

According to the master Doc, the Drive layout is:

```
<lab root>/
├── Systems Performance Lab        (master Google Doc: curriculum, progress, ledger)
├── 00 Starter Kit/                00-preflight.sh, 01-install-basics.sh, ...
└── Daily Lessons/
    ├── YYYY-MM-DD_C01-L01_<short-title>/
    │   ├── lesson.md or a Google Doc     the full lesson card
    │   ├── run.sh / 0N-<name>.sh         Bash scripts (setup.sh, cleanup.sh)
    │   ├── main.go, go.mod, go.sum       only when custom Go is needed
    │   ├── experiment.json               manifest
    │   └── result template (often a Google Doc)
    └── YYYY-MM-DD_C06-SETUP01_<title>/   setup lessons use a SETUPnn suffix
```

The Doc's ownership rules, which the sync must respect:

- **The master Doc owns** lesson order, protocol, choices and progress.
- **Drive lesson folders** hold immutable or versioned snapshots of each
  lesson's code and evidence. A corrected script gets an explicit version,
  so the sync must never overwrite an older copy silently.
- **Nick's results** (`result.md` and raw output) come from real runs on the
  lab box. The Doc expects them to be pasted or uploaded to the lesson
  folder.
- **lab-tools** is the home for reusable helpers that are promoted out of
  lessons.

Today, the files get from Drive to the box by manual download, and results
go back by pasting. This tool replaces both.
