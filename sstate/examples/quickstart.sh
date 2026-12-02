#!/bin/sh
# quickstart.sh — sstate round trip on a FICTIONAL example plan.
#
# Usage: SSTATE=/path/to/sstate sh quickstart.sh [scratch-dir]
#
# Creates a throwaway coordination dir (default: a new mktemp dir), plans
# four made-up chunks, and walks one chunk through claim, heartbeat, a
# contention attempt by a second actor (must exit 3), start and complete.
# Run it on a new host after building sstate to verify the install. It never
# touches a real coordination folder unless you pass one: don't.
set -eu

SSTATE=${SSTATE:-sstate}
DIR=${1:-$(mktemp -d "${TMPDIR:-/tmp}/sstate-quickstart.XXXXXX")}
SSTATE_DIR=$DIR
SSTATE_PLAN=example-plan
export SSTATE_DIR SSTATE_PLAN

run() {
	echo "+ sstate $*"
	"$SSTATE" "$@"
}

run init
run plan create --actor alice --title "Example plan (fictional)" \
	--description "Made-up plan used by examples/quickstart.sh" example-plan

run chunk add --actor alice --owner-side team-a --title "Write the schema" schema
run chunk add --actor alice --owner-side team-b --title "Build the API" --dep schema api
run chunk add --actor alice --title "Write the docs" --dep api docs
run chunk add --actor alice --title "Set up CI" ci

# alice leases the schema chunk; the scope names the folder she will modify.
run claim --actor alice --ttl 15m --scope "$DIR/work/schema" schema
run heartbeat --actor alice --ttl 30m schema

# bob tries to claim the same chunk: a live lease is never stolen, and the
# CLI exits 3 (lease conflict).
echo "+ sstate claim --actor bob schema   (expected to fail with exit 3)"
set +e
"$SSTATE" claim --actor bob schema
code=$?
set -e
if [ "$code" -ne 3 ]; then
	echo "quickstart: expected exit 3 for the contended claim, got $code" >&2
	exit 1
fi

run start --actor alice schema
run complete --actor alice --message "schema landed (example)" schema

# bob takes another chunk, then hands it back.
run claim --actor bob ci
run release --actor bob --message "not today (example)" ci
run note --actor bob --chunk api "API work can start: schema is done (example)"

run status
run events --limit 20
run export --out "$DIR/BOARD.md"

echo "quickstart: OK (coordination dir: $DIR)"
