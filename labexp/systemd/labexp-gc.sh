#!/bin/sh
# Daily labexp garbage collection (plan section 6.1, build item B8).
#
#   1. labexp gc --max-gb 10: prunes bulky run files, removes stale orphan run
#      dirs, and writes the artifact commits that the newest run of every
#      failure fingerprint still needs to a keep file.
#   2. labext gc --keep 5 --keep-commit <name@commit>...: deletes old artifact
#      bundles except the newest 5 good commits, the current commit, and every
#      commit in the keep file.
#
# Step 2 is skipped (exit 0) when the labext store does not exist yet, and is
# never run when step 1 failed: without the keep file it could delete a bundle
# that a kept failure needs for replay.
#
# Environment (all optional):
#   LABEXP_BIN, LABEXT_BIN    binaries (default ~/.local/bin/labexp, labext)
#   LABEXT_STORE              labext store (default ~/.local/share/labext)
#   LABEXP_GC_MAX_GB          artifact cap in GiB (default 10)
#   LABEXT_GC_KEEP            good commits kept per artifact (default 5)
#   LABEXP_GC_DRY_RUN=1       pass --dry-run to both commands
#   LABEXP_DB, LABEXP_ARTIFACTS are read by labexp itself.
set -u

LABEXP=${LABEXP_BIN:-$HOME/.local/bin/labexp}
LABEXT=${LABEXT_BIN:-$HOME/.local/bin/labext}
STORE=${LABEXT_STORE:-$HOME/.local/share/labext}
MAX_GB=${LABEXP_GC_MAX_GB:-10}
KEEP=${LABEXT_GC_KEEP:-5}

dry=
[ "${LABEXP_GC_DRY_RUN:-}" = 1 ] && dry=--dry-run

keepfile=$(mktemp "${TMPDIR:-/tmp}/labexp-keep-commits.XXXXXX") || exit 1
trap 'rm -f "$keepfile"' EXIT

echo "labexp-gc: labexp gc --max-gb $MAX_GB ${dry:+$dry }--keep-artifact-commits"
# shellcheck disable=SC2086
if ! "$LABEXP" gc --max-gb "$MAX_GB" $dry --keep-artifact-commits "$keepfile"; then
	echo "labexp-gc: labexp gc failed; not running labext gc" >&2
	exit 1
fi

if [ ! -d "$STORE/artifacts" ]; then
	echo "labexp-gc: no labext store at $STORE; nothing more to do"
	exit 0
fi

set -- --store "$STORE" --keep "$KEEP"
[ -n "$dry" ] && set -- "$@" --dry-run
while IFS= read -r line || [ -n "$line" ]; do
	case $line in
	'' | '#'*) continue ;;
	esac
	set -- "$@" --keep-commit "$line"
done <"$keepfile"

echo "labexp-gc: labext gc ${dry:+$dry }(keeping $KEEP good commits per artifact)"
"$LABEXT" gc "$@"
