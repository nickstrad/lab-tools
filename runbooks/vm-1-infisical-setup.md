# vm-1: Infisical secrets setup and SSH pain points

Written 2026-12-03 from nickstradlab, for an agent working **on vm-1**. This
runbook explains why the setup couldn't be done remotely and lists the steps
to do locally.

Background: [secrets/README.md](../secrets/README.md) covers how
`lab-secrets` works. The plan is in nickstradlab's lab notebook at
`~/AI/writeups/infisical-secrets-plan.md`. Its status entry is
`~/AI/data/infisical-secrets.md`.

## Current state (2026-12-03)

- **Infisical Cloud:** US region (`app.infisical.com`). The project is
  `nick_strad_software`, ID `7d05619f-79b0-4947-a67f-04c731cc2b0d`, which
  isn't secret. Environments are `dev`, `staging` and `prod`. The folders
  `/shared`, `/nickstradlab`, `/vm-1` and `/mac` exist in `prod` and `dev`.
- **`prod:/shared` contents:** `PERPLEXITY_API_KEY`, `BROWSER_USE_API_KEY`,
  `CLOUDFLARE_R2_API_TOKEN`, `RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID` and
  `RCLONE_CONFIG_LABBACKUP_SECRET_ACCESS_KEY`. The vm-1 folder `prod:/vm-1`
  is empty.
- **nickstradlab:** migrated. Its `~/.secrets/` was deleted, and it logs in
  with its own machine identity.
- **vm-1:** not started. Secrets are still plaintext in
  `/root/Software/.secrets/`. At least `yt-transcribe.env` and
  `gemini-neon.env` are known, because the agent orch scripts source them.
  The full list is unknown, since vm-1 hasn't been inventoried.
- **MacBook:** not started.

## Pain points

### 1. nickstradlab can't SSH to vm-1

Seen on 2026-12-03 with Tailscale 1.104.7 on nickstradlab.

```
$ tailscale ssh root@vm-1 ...
No ED25519 host key is known for vm-1.tail7037e9.ts.net. and you have requested strict checking.
Host key verification failed.
$ ssh vm-1 ...
Host key verification failed.
```

Causes, all confirmed on nickstradlab:

- **No node on the tailnet runs Tailscale SSH.** `tailscale status --json`
  shows `sshHostKeys = 0` for every peer, vm-1 included, and
  `tailscale debug prefs` on nickstradlab shows `"RunSSH": false`. When the
  target doesn't run Tailscale SSH, `tailscale ssh` falls back to the system
  `ssh` client, and that client needs the host key in `known_hosts`.
- **nickstradlab has no entry for vm-1 in `known_hosts`.** Its `~/.ssh`
  contains only `authorized_keys`.
- **nickstradlab has no SSH client key.** It has no `id_*` files, so plain
  `ssh` would fail at authentication even after the host key was accepted.
- **Agents shouldn't accept a host key blindly.** The Claude Code
  permission classifier on nickstradlab also blocked the remote attempts,
  because accepting a new host key is the user's trust decision.

Fix options. Pick one; either needs nick:

- **A. Enable Tailscale SSH on vm-1 (recommended).**
  1. On vm-1, run `sudo tailscale set --ssh`. Check with
     `tailscale debug prefs | grep RunSSH`.
  2. In the tailnet policy file, use an `ssh` rule with action `accept`,
     not `check`, for nick's devices to `root` on vm-1. Check mode needs a
     browser re-auth, which non-interactive agents can't complete.
  3. On nickstradlab, `tailscale status --json` should then show
     `sshHostKeys > 0` for vm-1. Run `tailscale ssh root@vm-1 true`.
  4. No SSH keys or `known_hosts` handling are needed. Access follows tailnet
     identity and ACLs.
- **B. Use plain sshd.**
  1. Generate a key on nickstradlab with `ssh-keygen -t ed25519`, and add its
     `.pub` to vm-1's `/root/.ssh/authorized_keys`.
  2. On vm-1, read the host key fingerprint with
     `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`.
  3. nick runs `ssh root@vm-1 true` on nickstradlab and checks that the
     fingerprint matches before answering yes.

**Until one of these is done, all vm-1 work has to happen in a session
running on vm-1 itself.**

### 2. Setting up the machine identity needs a terminal

The client secret must not pass through an agent's context, a command line
or shell history.

- `secrets/setup-machine-identity.sh` prompts on `/dev/tty`, writes
  `~/.config/lab-secrets/client-id` and `client-secret` (mode 600, in a
  mode 700 directory), and refuses to overwrite existing files. It was
  written on nickstradlab and **may not be committed yet**. Check
  `git -C <lab-tools> log -- secrets/setup-machine-identity.sh`.
- If the script isn't there, nick does the same by hand:
  ```sh
  umask 077; mkdir -p ~/.config/lab-secrets
  read -rs id; printf '%s' "$id" > ~/.config/lab-secrets/client-id
  read -rs sec; printf '%s' "$sec" > ~/.config/lab-secrets/client-secret
  ```
- nick runs this step himself. The agent only checks the result with
  `lab-secrets paths`, which should show `auth=machine`.

### 3. The free plan allows 5 identities

So far the account uses nick's user and the nickstradlab machine identity.
vm-1 needs a third identity, named `vm-1`, with Universal Auth and the
project role Viewer. nick creates it in the dashboard. That leaves 2 slots.

### 4. A machine identity can only read

While `~/.config/lab-secrets/client-*` exists, **every** `lab-secrets` call
on that machine uses the machine identity, which has the read-only Viewer
role. Writes, such as importing vm-1's secrets, need nick's user session.
Use `infisical login` (browser), then call `infisical secrets-manager
secrets create ...` directly, not through `lab-secrets`. Alternatively, nick
adds the values in the dashboard.

### 5. CLI install and spelling

- Install from the artifacts host. The old Cloudsmith repo stopped serving
  on 2026-09-16, and a stale Cloudsmith apt source makes `apt-get update`
  fail.
- Commands are under `infisical secrets-manager`. `secrets delete` defaults
  to `--type personal`, so pass `--type shared --yes`.
- The host folder comes from `hostname -s`. Check that this prints `vm-1`,
  or set `LAB_SECRETS_HOST=vm-1`.

### 6. Orch scripts still source plaintext files

These scripts in the object-store and mini-gateway repos source the vm-1
files directly:

| File | Lines (2026-12-03) |
| --- | --- |
| `object-store/agent_work/orch/launch.sh` | 26–27 (`neon`, `neon-or`) |
| `object-store/agent_work/orch/seat-probe.sh` | 12 |
| `mini-gateway/agent_work/orch/launch.sh` | 35–36 (`neon-oc`, `neon-or`) |

Each one runs `set -a; . /root/Software/.secrets/yt-transcribe.env;
. /root/Software/.secrets/gemini-neon.env; set +a; opencode run ...`. The
same lines appear in their chunk worktrees, such as `object-store-c05-*`,
`-c09-*` and `mini-gateway-c06-*`/`-c10-*`. Both STATE.md files also
mention the paths.

Replace the sourcing with `lab-secrets run -- opencode run ...`, or put
`eval "$(lab-secrets export)"` inside `inner`. Change the main checkouts
through each repo's normal review flow, and don't edit chunk worktrees that
another agent holds a lease on.

## Steps on vm-1

Run these as the user that owns `/root/Software` (root). Stop and ask nick
at each **[nick]** step.

1. **[nick]** Create the `vm-1` machine identity (pain point 3).
2. **Install the CLI** (pain point 5):
   ```sh
   grep -rlE 'cloudsmith.*infisical' /etc/apt/sources.list.d/ 2>/dev/null | xargs -r rm -f
   curl -1sLf 'https://artifacts-cli.infisical.com/setup.deb.sh' | bash
   apt-get update && apt-get install -y infisical
   infisical --version
   ```
3. **Get lab-tools:** clone or pull `github.com/nickstrad/lab-tools` (`main`
   at `e98d234` or later), for example into `/root/Software/lab-tools`. Then
   run `ln -s /root/Software/lab-tools/secrets/lab-secrets /usr/local/bin/lab-secrets`
   and `/root/Software/lab-tools/secrets/test.sh`. All tests should pass.
4. **Inventory before changing anything.** Salt `'<phrase>'` is the literal
   string nick used on nickstradlab. The comparison only works if the salt
   matches.
   ```sh
   LAB_INVENTORY_SALT='<phrase>' LAB_SECRETS_HOST=vm-1 \
     /root/Software/lab-tools/secrets/secret-inventory.sh /root/Software/.secrets > /root/inv-vm-1.tsv
   ```
   Get the file to nickstradlab, by any route nick chooses. On nickstradlab,
   run `secret-inventory.sh compare ~/inv-nickstradlab.tsv inv-vm-1.tsv`.
   nickstradlab's baseline holds `PERPLEXITY_API_KEY`,
   `BROWSER_USE_API_KEY` and `file:cloudflare_r2.txt`. The output contains
   names and fingerprints only.
5. **Reconcile.** For each name marked `differs`, nick decides which copy is
   current. Rotate any key that may have leaked.
6. **[nick]** Run `infisical login` on vm-1 (user session, needed for
   writes). Over a headless SSH session, the CLI falls back to terminal
   prompts.
7. **Import vm-1's values** without putting them in argv or the transcript:
   ```sh
   umask 077; t=$(mktemp "${XDG_RUNTIME_DIR:-/dev/shm}/lab-import.XXXXXX")
   cat /root/Software/.secrets/<file>.env > "$t"     # only names that aren't already in /shared
   infisical secrets-manager secrets create --file "$t" \
     --projectId 7d05619f-79b0-4947-a67f-04c731cc2b0d --env prod --path /shared   # or /vm-1 for host-only values
   rm -f "$t"
   ```
   Put API keys usable from any machine in `/shared`, such as Gemini or
   OpenRouter keys. Put values that only make sense on vm-1 in `/vm-1`.
   `create` fails if a name already exists, so use `update` for an
   intentional change.
8. **[nick]** Set up the machine identity (pain point 2). Check that
   `lab-secrets paths` shows `auth=machine env=prod folders=/shared,/vm-1`.
9. **Verify by hash before deleting anything**, for each imported name:
   ```sh
   a=$(sed -n 's/^NAME=//p' /root/Software/.secrets/FILE | sha256sum); b=$(lab-secrets get NAME | sha256sum); [ "$a" = "$b" ] && echo match
   ```
   Quoted values in the source file need the quotes stripped first.
10. **Switch the consumers** (pain point 6). Run one `neon` seat probe to
    confirm.
11. **Remove the plaintext copies.** Delete them from
    `/root/Software/.secrets/` only after steps 9 and 10 pass. Rerun the
    inventory and expect only `~/.config/lab-secrets/` to remain.
12. **Record the result.** Update vm-1's lab notebook entry, and tell
    nickstradlab so it can update `~/AI/data/infisical-secrets.md`. Record
    names, folders and verification, never values.

## Don't

- Print, echo or `cat` secret values into a transcript, or pass them as
  command-line arguments.
- Accept SSH host keys on nick's behalf.
- Delete plaintext copies before the hash check and the consumer switch both
  pass.
- Store client secrets anywhere except `~/.config/lab-secrets/` with mode
  600.
