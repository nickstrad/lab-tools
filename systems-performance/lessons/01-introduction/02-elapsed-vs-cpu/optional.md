# Optional — Preserve timing evidence

From this lesson directory, save both output streams into a fresh private file:

```bash
timing_file=$(mktemp "${TMPDIR:-/tmp}/elapsed-vs-cpu.XXXXXX") || exit 1
bash ./run.sh >"$timing_file" 2>&1
timing_status=$?
cat "$timing_file"
printf 'Exit %s; evidence: %s\n' "$timing_status" "$timing_file"
```

[mktemp](../../../tools/index.md#mktemp) creates the file; [cat](../../../tools/index.md#cat) displays it. Retain locally or remove that exact file with `rm -- "$timing_file"`. Check both digests and exit status before interpreting timings.

Go tool idea: Parse timing rows and compare elapsed and total CPU seconds, checking units and success. Include failing and passing fixtures; note that client CPU cannot establish server wait time.

Blog seed: Why a slow database proxy request can consume almost no client CPU.
