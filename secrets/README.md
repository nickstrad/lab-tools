# secrets

Shared lab credentials live in Infisical Cloud (US, `app.infisical.com`), in
project `nick_strad_software` (ID `7d05619f-79b0-4947-a67f-04c731cc2b0d`).
These scripts wrap the official `infisical` CLI. They contain no Infisical
API client of their own.

| File | Purpose |
| --- | --- |
| `lab-secrets` | Run commands with secrets, export them for direnv, back them up |
| `secret-inventory.sh` | Find credential copies on a machine and compare machines without revealing values |
| `test.sh` | Offline tests: fake `infisical`, temporary HOME, no network |
| `setup-machine-identity.sh` | Prompts on a terminal for a machine identity's client ID and secret, then writes `~/.config/lab-secrets/client-{id,secret}` (mode 600). It never overwrites existing files |

Both scripts are Bash 3.2 compatible, so they run on macOS `/bin/bash`.

## What is stored (prod)

| Folder | Name | Used by |
| --- | --- | --- |
| `/shared` | `PERPLEXITY_API_KEY` | `pplx-search` |
| `/shared` | `BROWSER_USE_API_KEY` | `bu-cloud` |
| `/shared` | `CLOUDFLARE_R2_API_TOKEN` | Cloudflare account API token (`cfat_...`), formerly `~/.secrets/cloudflare_r2.txt` |

These values were moved from nickstradlab's `~/.secrets/` on 2026-12-03,
checked against the originals by hash, and then the local copies were
deleted. `CLOUDFLARE_R2_API_TOKEN` is a Cloudflare API token, **not** the R2
S3 key pair (`RCLONE_CONFIG_LABBACKUP_ACCESS_KEY_ID` / `_SECRET_ACCESS_KEY`)
that `artifact-backup` loads. Once that pair exists, store it in Infisical
and run the backup with `ARTIFACT_BACKUP_SECRET_SOURCE=environment
lab-secrets run -- ...`. The loader already supports that mode.

## Layout

| Folder (envs `prod`, `dev`) | Contents |
| --- | --- |
| `/shared` | Values every machine may use |
| `/nickstradlab`, `/vm-1`, `/mac` | Host-only values, or overrides of `/shared` |

`lab-secrets` fetches `--path /shared --path /<host>`. On the CLI, repeated
paths merge and the last one wins. This was checked live on 2026-12-03, so
the setup needs no secret imports. The host is `$LAB_SECRETS_HOST` or the
short hostname. On the MacBook, set `LAB_SECRETS_HOST=mac` in the shell rc.
The environment is `$LAB_SECRETS_ENV`, defaulting to `prod`.

## Install

```sh
# Ubuntu (the Cloudsmith repo stopped serving 2026-09-16)
curl -1sLf 'https://artifacts-cli.infisical.com/setup.deb.sh' | sudo -E bash
sudo apt-get update && sudo apt-get install -y infisical
ln -s ~/Software/lab-tools/secrets/lab-secrets ~/.local/bin/lab-secrets   # done on nickstradlab
```

Tested with CLI 0.45.17. Commands are under `infisical secrets-manager`
(`run`, `secrets {get,create,update,delete,export}`, `folders`, `projects`).

## Usage

```sh
lab-secrets paths                       # project, env, folders, auth mode
lab-secrets run -- pplx-search "query"  # inject /shared + /<host> into one process
lab-secrets get PERPLEXITY_API_KEY      # print one merged value
lab-secrets names                       # merged names, no values
lab-secrets backup ~/secure/backups     # JSON per folder, mode 0600 (free plan has no versioning)
lab-secrets --env dev run -- make test
```

Interactive shortcuts, so that a plain `pplx-search` or `bu-cloud` fetches
its key. Add these to `~/.zshrc` by hand:

```sh
if command -v lab-secrets >/dev/null 2>&1; then
    pplx-search() { lab-secrets run -- pplx-search "$@"; }
    bu-cloud() { lab-secrets run -- bu-cloud "$@"; }
fi
```

Scripts and agents should call `lab-secrets run -- <tool>` explicitly.

direnv `.envrc` in a project:

```sh
eval "$(lab-secrets export)"
```

Add or change secrets with the CLI or the dashboard. To add from a file,
keep the file on tmpfs and delete it afterwards. Don't put values on the
command line, because they end up in shell history and `ps`.

```sh
infisical secrets-manager secrets create --file "$XDG_RUNTIME_DIR/new.env" \
  --projectId 7d05619f-79b0-4947-a67f-04c731cc2b0d --env prod --path /shared
```

`create` fails if the name already exists, and `update` fails if it doesn't.
`delete` defaults to `--type personal`, so pass `--type shared --yes`.

## Authentication

- **Interactive** (default): uses your `infisical login` profile.
- **Machine identity** (headless boxes and systemd): put the Universal Auth
  credentials in `~/.config/lab-secrets/client-id` and `client-secret`
  (directory 0700, files 0600). `lab-secrets` refuses a client secret that
  group or others can read. It passes the credentials to `infisical login`
  through `INFISICAL_UNIVERSAL_AUTH_CLIENT_ID` and `_SECRET`, never on the
  command line. It caches the token in `$XDG_RUNTIME_DIR/lab-secrets-<uid>/token`
  for `LAB_SECRETS_TOKEN_MINUTES` (default 10; 0 disables the cache) and
  passes it on as `INFISICAL_TOKEN`.
- An `INFISICAL_TOKEN` already in the environment is used as-is.

`lab-secrets` sets `INFISICAL_DISABLE_TELEMETRY=1` unless the caller has
already set that variable.

## Other machines

To set up vm-1, including the SSH problem that blocks remote setup, see
[../runbooks/vm-1-infisical-setup.md](../runbooks/vm-1-infisical-setup.md).

## Inventory and reconciliation

```sh
./secret-inventory.sh > /tmp/inv-$(hostname -s).tsv      # prompts for a salt; same salt on every machine
./secret-inventory.sh compare inv-*.tsv                   # differs | dynamic | one-host | same
```

It scans these places:

- shell startup files
- `~/.config/lab-shell`
- `~/.secrets/*` (a file with no `NAME=value` lines is fingerprinted whole
  as `file:<name>`)
- systemd user `Environment=` and `EnvironmentFile=`
- `.env`, `.env.*`, `*.env` and `.envrc` under `~/Software` and `~/AI`
- any extra paths given as arguments

It reports only credential-looking names unless you pass `--all-names`. The
fingerprint is `sha256(salt NUL value)` truncated to 12 hex digits. A value
built at runtime (`$VAR`, `$(cmd)`) is reported as `dynamic`.

## Tests

```sh
./test.sh
```

Live checks done on 2026-12-03 on nickstradlab:

- `paths`, `run`, `names` and `export` against the empty project.
- Repeated-`--path` merge order, using dummy values in `dev` that were
  deleted afterwards.

Machine-identity login was verified live on nickstradlab on 2026-12-03. The
check was `auth=machine`, with `artifact-backup.service` running through
`lab-secrets`. The CLI does read `INFISICAL_UNIVERSAL_AUTH_CLIENT_ID` and
`_SECRET`, even though `infisical login --help` doesn't list them. While
`~/.config/lab-secrets/client-*` exists, interactive `lab-secrets` calls also
use the machine identity's read-only Viewer role. Use `infisical` directly or
the dashboard to write.

## Limits (free plan)

- 5 identities in total, human and machine.
- No secret versioning, so run `backup` before bulk edits.
- No per-folder roles, so a machine identity with the Viewer role can read
  every folder.
