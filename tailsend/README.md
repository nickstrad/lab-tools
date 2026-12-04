# tailsend

Send files and folders between tailnet machines: the Mac
(`nick-strad-macbook-prod`), the lab box (`nickstradlab`) and `vm-1`.

```sh
tailsend/tailsend hosts                      # aliases and who is online
tailsend/tailsend check lab                  # test the route before sending
tailsend/tailsend send lab ./notes.md ./data # send files and folders
tailsend/tailsend send vm-1 --to /srv/x ./build.tar.gz
tailsend/tailsend get                        # on Linux: collect Taildrop files
```

Undecided setup choices and untested routes are listed in
[OPEN-QUESTIONS.md](OPEN-QUESTIONS.md).

Optional: put it on your PATH with
`ln -s "$PWD/tailsend/tailsend" ~/.local/bin/tailsend`.

## How it sends

`send` picks one of two transports:

| Transport | Used when | Lands in | Folders |
| --- | --- | --- | --- |
| rsync over SSH | `ssh user@host` works without a password prompt | `~/Downloads/` on the remote, or `--to <dir>` | Copied as folders, and an interrupted send resumes |
| Taildrop (`tailscale file cp`) | SSH does not work | Mac: `~/Downloads` automatically. Linux: the Tailscale inbox until you run `tailsend get` | Packed into `<name>.tar.gz` first |

Force a transport with `--rsync` or `--drop`. Use `-n` to print the commands
without running them.

## Routes checked on 2026-12-03

| From → to | Transport | Why |
| --- | --- | --- |
| Mac → lab, Mac → vm-1 | rsync | The Mac has SSH keys for both (`vm-1` logs in as `root` through `~/.ssh/config`) |
| vm-1 → Mac | Taildrop | Works with no setup because vm-1 runs as root |
| lab → Mac, lab → vm-1 | Taildrop | Needs root or the operator setting on lab. See below |
| anything → Mac by SSH | — | Remote Login is off on the Mac, so port 22 refuses connections |

### Why lab can't send to the Mac by SSH

rsync needs an SSH server on the receiving machine. The Mac has Remote Login
turned off. You can turn it on in System Settings → General → Sharing →
Remote Login, but you don't need to: Taildrop reaches the Mac without SSH.

### One-time fix on Linux hosts

On Linux, Taildrop (send and receive) is limited to root or the user that
Tailscale treats as its **operator**. Without that setting, `tailscale file`
reports `Access denied`, so `tailsend` retries with `sudo`. To skip sudo from
now on, run this once on nickstradlab:

```sh
sudo tailscale set --operator=$USER
```

vm-1 needs no change because you log in there as root.

### macOS note

The App Store / GUI build of Tailscale runs its CLI in a sandbox that cannot
open files by path (`the GUI version of Tailscale on macOS runs in a macOS
sandbox that can't read files`). `tailsend` sends each file through stdin
(`tailscale file cp --name <file> - host:`), which works everywhere. The CLI
lives at `/Applications/Tailscale.app/Contents/MacOS/Tailscale` and is not on
PATH by default. The script finds it there.

## Host aliases

[`hosts.conf`](hosts.conf) maps short names to Tailscale machine names and SSH
users:

```
mac / macbook          -> nick-strad-macbook-prod  (nick)
lab / linux            -> nickstradlab             (nick)
vm-1 / vm              -> vm-1                     (root)
```

You can also use any Tailscale machine name or MagicDNS name directly. Set
`TAILSEND_HOSTS` to use another config file, and `TAILSEND_DEST` to change
the default rsync folder (relative to the remote home).

## Useful Tailscale commands

On the Mac, replace `tailscale` with
`/Applications/Tailscale.app/Contents/MacOS/Tailscale`, or add
`alias tailscale=/Applications/Tailscale.app/Contents/MacOS/Tailscale` to your
shell config.

Finding machines:

| Command | Shows |
| --- | --- |
| `tailscale status` | Every peer: IP, machine name, owner, OS, online/offline. The first line is this machine |
| `tailscale status --json \| jq '.Peer[] \| {HostName, DNSName, Online}'` | The same as structured data, including the full MagicDNS name |
| `tailscale status --self --peers=false` | Only this machine |
| `tailscale ip -4 vm-1` | One peer's Tailscale IP |
| `tailscale whois 100.70.66.48` | Which machine and user own an IP |
| `tailscale file cp --targets` | Machines you can send Taildrop files to |

Checking a connection:

| Command | Shows |
| --- | --- |
| `tailscale ping vm-1` | Whether the peer answers, and if the path is direct or relayed (DERP) |
| `tailscale netcheck` | This machine's NAT type and the latency to each relay |
| `ssh -o BatchMode=yes nick@nickstradlab true` | Whether key-based SSH works, without a password prompt |
| `tailscale debug prefs \| grep -i operator` | (Linux) The user allowed to run Taildrop without sudo |

Moving files by hand:

| Command | Does |
| --- | --- |
| `tailscale file cp ./f vm-1:` | Sends a file by Taildrop. Keep the trailing colon |
| `tailscale file cp --name f.txt - vm-1: < ./f` | Sends from stdin. Needed with the macOS GUI build |
| `tailscale file get ~/Downloads` | (Linux) Moves files out of the inbox. Add `--wait` or `--loop` to wait for files to arrive |
| `rsync -avz --partial ./dir nick@nickstradlab:Downloads/` | Copies over SSH. Resumes and keeps folder structure |
| `tailscale ssh root@vm-1` | Tailscale SSH, if it is turned on there (`sudo tailscale set --ssh`) |
