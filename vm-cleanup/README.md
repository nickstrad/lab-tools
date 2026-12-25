# vm-cleanup

Evidence-based disk cleanup for a lab VM. It clears the Go build cache and
prunes Docker build cache, images and (only on request) volumes, using
last-used evidence and age thresholds read at runtime.

**Anything labeled `cleanup.keep=true` is never removed.** See
[PROTOCOL.md](PROTOCOL.md).

```sh
./cleanup.sh                                  # dry-run: evidence, protected items, estimated reclaim
./cleanup.sh --apply                          # remove; prints before/after df and per-category amounts
./cleanup.sh --apply --include-anon-volumes   # what the vm-1 disk guard runs at 93%
./cleanup.sh --help                           # thresholds: --docker-cache-until, --image-max-age-days, ...
```

The script needs bash, GNU coreutils and util-linux `flock`. For the Docker part
it also needs the Docker CLI with daemon access and `jq`. Exit status: 0 ok,
1 a removal failed, 2 usage or dependency error, 3 another run holds the lock.
The last output line is always `ACTIONS: …`.

- [SKILL.md](SKILL.md): the operating loop for agents (evaluate, find new
  scenarios, extend, dry-run, apply, record).
- [scenarios/](scenarios/README.md): per-environment disk-growth write-ups.
  [vm-1](scenarios/vm-1.md) is the first.

On vm-1 the guard (`/root/bin/disk-guard.sh`, `disk-guard.timer`) calls an
installed copy at `/root/bin/vm-cleanup.sh`. After a change lands on `main`,
refresh the copy:

```sh
install -m 0755 vm-cleanup/cleanup.sh /root/bin/vm-cleanup.sh
```
