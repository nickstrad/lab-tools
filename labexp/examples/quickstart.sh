#!/usr/bin/env bash
# Run a deterministic local experiment and check its evidence in a fresh store.
set -euo pipefail
labexp_bin=${LABEXP:-labexp}
# Use the data filesystem so the 20 GiB disk guard measures the same
# volume as a normal run. On the lab host /tmp is a smaller tmpfs.
data_home=${XDG_DATA_HOME:-$HOME/.local/share}
mkdir -p -- "$data_home"
demo_dir=$(mktemp -d "$data_home/labexp-demo.XXXXXXXX")
trap 'rm -rf -- "$demo_dir"' EXIT
export LABEXP_DB="$demo_dir/quickstart.db" LABEXP_ARTIFACTS="$demo_dir/artifacts"
cat > "$demo_dir/manifest.yaml" <<YAML
apiVersion: labexp/v1
repo:
  slug: quickstart
  localPath: $demo_dir
experiments:
  - slug: print-seed
    kind: script
    backend: local
    seedMode: loop
    command:
      argv: ["/usr/bin/printf", "seed=%s\\n", "{{.Seed}}"]
      parser: exit-code
    resources:
      estCpuMillis: 100
      estMemoryMb: 64
      maxMemoryMb: 128
      timeoutSec: 15
YAML
"$labexp_bin" init >/dev/null
"$labexp_bin" exp apply "$demo_dir/manifest.yaml" >/dev/null
"$labexp_bin" run --seeds 41..42 quickstart/print-seed >/dev/null
"$labexp_bin" replay --seed 42 1 >/dev/null
"$labexp_bin" query --json "SELECT status, seed_base, seed_count, attempt FROM runs ORDER BY id" |
  python3 -c 'import json,sys; rows=json.load(sys.stdin)["rows"]; assert rows == [["passed",41,2,1],["passed",42,1,2]], rows'
test -s "$LABEXP_ARTIFACTS/quickstart/print-seed/1/result.json"
grep -Fxq 'seed=42' "$LABEXP_ARTIFACTS/quickstart/print-seed/2/stdout.log"
echo 'Quickstart passed: seeds 41 and 42 ran, and replay of seed 42 passed.'
