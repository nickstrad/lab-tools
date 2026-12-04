# tailsend: open questions

Things not yet decided or verified as of 2026-12-03. Each item says what is
known, what is unknown, and how to settle it.

## Setup to decide

1. **Set the Tailscale operator on nickstradlab?**
   Without it, every Taildrop send or `get` on lab needs `sudo`. Fix:
   `sudo tailscale set --operator=$USER` (one time, on lab).
   Decide: yes, or keep sudo.

2. **Turn on Remote Login on the Mac?**
   With it on, lab and vm-1 could rsync into the Mac: full folders, any
   destination path, and resumable transfers. Without it, transfers to the
   Mac use Taildrop and always land in `~/Downloads` (folders arrive as
   `.tar.gz`). Trade-off: SSH on the Mac is open to the tailnet, and lab and
   vm-1 would need their public keys in the Mac's `~/.ssh/authorized_keys`.
   Decide: keep Taildrop only, or enable it.

3. **Let lab SSH to vm-1?**
   Today lab → vm-1 fails with `Host key verification failed`, and lab has
   no key for vm-1 (see [runbooks/vm-1-infisical-setup.md](../runbooks/vm-1-infisical-setup.md)).
   If this is fixed, lab → vm-1 uses rsync instead of Taildrop. Options:
   Tailscale SSH on vm-1 (`sudo tailscale set --ssh`), or a key from lab
   plus a `known_hosts` entry. Decide: which, or leave it on Taildrop.

4. **Should vm-1 → lab use SSH?**
   Not tested. vm-1 is probably missing a key for `nick@nickstradlab` too.
   Run `tailsend check lab` on vm-1 to find out.

## Not yet verified

5. **lab → Mac and lab → vm-1 through the sudo fallback.** The fallback
   code is written, but no one has run it because it needs a password at
   the terminal. Run on lab: `tailsend/tailsend send mac <file>`.

6. **`tailsend get` with sudo on lab.** This was only tested on vm-1, as
   root. The lab inbox holds a test file (`stdin-test.txt`) to try it with.

7. **Large transfers.** Only small test files were sent. It's unknown how
   Taildrop compares to rsync for multi-GB files, or what happens when a
   Taildrop send is interrupted (rsync resumes with `--partial`; Taildrop
   may start over).

8. **The Mac when it is asleep or offline.** Taildrop to a sleeping Mac
   probably fails rather than queueing. Not tested.

## Design questions

9. **Default rsync destination.** Currently `~/Downloads` on the remote (on
   vm-1 that is `/root/Downloads`). Should it be a dedicated folder such as
   `~/inbox`? This can be set per run with `--to` or `TAILSEND_DEST`.

10. **Unpack folders on arrival?** Taildrop folders arrive as `.tar.gz`.
    `tailsend get` could unpack them automatically. It does not yet.

11. **Pull mode.** There is no `tailsend pull <host> <path>` to fetch from
    a remote host. It would only work where SSH works (Mac → lab, Mac → vm-1).

12. **Install location.** The script runs from the repo checkout. Should
    `install-shell-tools.sh` (or a small installer) link it into
    `~/.local/bin` on each host?

13. **Other devices.** `glkvm`, `muse` and the iOS devices are not in
    `hosts.conf`. Add aliases for any of them?

14. **Rewrite in Go with tsnet?** tsnet puts a Tailscale node inside a Go
    program, so a small receiver on each host could accept files directly.
    That needs no SSH, no operator setting and no sudo, gets around the
    macOS sandbox, and allows any destination folder plus resumable folder
    transfers. Costs: an always-on receiver per host (systemd or launchd),
    one extra tailnet machine and auth key per host, and access rules to
    write. Worth it only if Bash plus the operator fix falls short.
