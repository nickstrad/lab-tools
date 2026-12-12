#!/usr/bin/env bash
# Answers: how did an agent commit one file straight to main and push it, and
#          what does each git command show along the way?
# Context: committing the linux-perf-60s.sh sudo fix (c5725cf) to main and
#          pushing it to GitHub, at the owner's request.
# Usage:   commit-and-push.sh            inspect only
#          commit-and-push.sh --commit MESSAGE PATH...
# Reading: without --commit it only reads. With --commit it stages PATH...,
#          commits them to the current branch and pushes it to origin.
# Date: 2026-12-12. Author: Claude (Opus 5.5). Changes state only with --commit.

set -euo pipefail

repo=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
cd "$repo"

# Which branch is checked out, and is it ahead of or behind origin?
# -s gives the short form; -b adds a "## branch...origin/branch [ahead N]" line.
printf '== git status -sb\n'
git status -sb

# What changed in tracked files, as a per-file summary. Untracked files (?? in
# status) never appear in git diff until they are staged with git add.
printf '== git diff --stat\n'
git diff --stat

# The last few commits, one line each, with branch and tag names beside them.
printf '== git log --oneline --decorate -5\n'
git log --oneline --decorate -5

if [[ "${1:-}" != --commit ]]; then
    exit 0
fi
if (( $# < 3 )); then
    printf 'Usage: %s --commit MESSAGE PATH...\n' "$0" >&2
    exit 2
fi
message=$2
shift 2

# Stage only the named paths, so other edits in the tree stay out of the commit.
git add -- "$@"

# --cached shows what is staged: exactly what the commit will contain.
printf '== git diff --cached --stat\n'
git diff --cached --stat

# -F - reads the message from stdin. A heredoc or pipe keeps a multi-line
# message (subject, blank line, body, trailers) intact without shell quoting.
printf '%s\n' "$message" | git commit -q -F -

printf '== new commit\n'
git log --oneline -1

# Push the current branch to the same name on origin. The output shows
# old..new commit ids for the remote branch.
branch=$(git rev-parse --abbrev-ref HEAD)
git push origin "$branch"
