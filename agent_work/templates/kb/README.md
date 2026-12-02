# kb/

Agent-maintained knowledge about this repo or host. `data/<topic>.md` is a
short entry, and `writeups/<topic>.md` is the long form it links to.
Entries cite evidence (paths, commits, commands) and are updated or marked
stale when the facts change. Entry format:

```markdown
---
title: <title>
summary: <one line>
tags: [<tag>, <tag>]
updated: <YYYY-MM-DD>
---

# <title>

<the facts another agent needs, plus one command that checks them>

[Read the writeup](../writeups/<topic>.md)
```

Optional ranked search: `kb init --root <this dir> --model none`, then
`kb --root <this dir> add data/<topic>.md`.
