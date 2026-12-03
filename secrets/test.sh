#!/usr/bin/env bash
# Offline tests for lab-secrets and secret-inventory.sh.
# Uses a temporary HOME and a fake `infisical`; needs no network or credentials.

set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

ok()   { printf 'ok   %s\n' "$1"; }
fail() { printf 'FAIL %s\n' "$1"; fails=$((fails + 1)); }
check() { if eval "$2"; then ok "$1"; else fail "$1"; fi; }

# ---------- secret-inventory.sh ----------
home=$work/home
mkdir -p "$home/Software/app" "$home/.config/systemd/user" "$home/extra"
cat >"$home/.zshrc" <<'EOF'
export PATH="$HOME/bin:$PATH"
export OPENAI_API_KEY="sk-same-value"
export GH_TOKEN=$(gh auth token)
EOF
cat >"$home/Software/app/.env" <<'EOF'
OPENAI_API_KEY=sk-same-value # trailing comment
DB_PASSWORD='p w'
PLAIN_SETTING=hello
EMPTY_TOKEN=
EOF
cat >"$home/Software/app/.env.example" <<'EOF'
OPENAI_API_KEY=placeholder
EOF
cat >"$home/.config/systemd/user/demo.service" <<EOF
[Service]
Environment="SERVICE_TOKEN=svc 1" OTHER=1
EnvironmentFile=-$home/extra/demo.env
EOF
printf 'FILE_SECRET=from-envfile\n' >"$home/extra/demo.env"

mkdir -p "$home/.secrets"
printf 'export R2_SECRET_ACCESS_KEY=r2val\n' >"$home/.secrets/r2.env"
printf 'raw-token-value\n' >"$home/.secrets/raw.txt"
inv() { HOME=$home LAB_SECRETS_HOST=hostA LAB_INVENTORY_SALT=salt1 "$here/secret-inventory.sh" "$@"; }
out=$(inv)

check 'inventory prints header' '[[ $(head -n1 <<<"$out") == $'"'"'host\tname\tfingerprint\tsource'"'"' ]]'
check 'no secret values in output' '! grep -qE "sk-same-value|p w|svc 1|from-envfile" <<<"$out"'
check 'non-credential names skipped' '! grep -qE $'"'"'\t(PATH|PLAIN_SETTING|OTHER)\t'"'"' <<<"$out"'
check '.env.example skipped' '! grep -q "env.example" <<<"$out"'
check 'empty value skipped' '! grep -q EMPTY_TOKEN <<<"$out"'
check 'dynamic value marked' 'grep -qE $'"'"'\tGH_TOKEN\tdynamic\t'"'"' <<<"$out"'
check 'systemd Environment= parsed' 'grep -q SERVICE_TOKEN <<<"$out"'
check 'EnvironmentFile= followed' 'grep -q FILE_SECRET <<<"$out"'
fps=$(awk -F '\t' '$2=="OPENAI_API_KEY"{print $3}' <<<"$out" | sort -u)
check 'same value -> same fingerprint (quoted vs bare+comment)' '[[ $(wc -l <<<"$fps") -eq 1 && ${#fps} -eq 12 ]]'
expected=$(printf 'salt1\0sk-same-value' | sha256sum | cut -c1-12)
check 'fingerprint is sha256(salt NUL value)' '[[ $fps == "$expected" ]]'
out2=$(HOME=$home LAB_SECRETS_HOST=hostA LAB_INVENTORY_SALT=salt2 "$here/secret-inventory.sh")
fp2=$(awk -F '\t' '$2=="OPENAI_API_KEY"{print $3; exit}' <<<"$out2")
check 'different salt -> different fingerprint' '[[ $fp2 != "$fps" ]]'
check '--all-names includes PLAIN_SETTING' 'inv --all-names | grep -q PLAIN_SETTING'
check '~/.secrets assignments scanned' 'grep -q R2_SECRET_ACCESS_KEY <<<"$out"'
check '~/.secrets raw file fingerprinted whole' 'grep -qE $'"'"'\tfile:raw.txt\t[0-9a-f]{12}\t'"'"' <<<"$out" && ! grep -q raw-token-value <<<"$out"'
check 'extra path argument scanned' 'inv "$home/extra/demo.env" | grep -c FILE_SECRET | grep -q 2'

# compare
inv >"$work/a.tsv"
sed -e 's/^hostA/hostB/' "$work/a.tsv" >"$work/b.tsv"
# Make hostB's DB_PASSWORD differ and add a name only hostB has.
awk -F '\t' -v OFS='\t' '$2=="DB_PASSWORD"{$3="000000000000"} {print}' "$work/b.tsv" >"$work/b2.tsv"
printf 'hostB\tONLY_B_KEY\tabcabcabcabc\tx:1\n' >>"$work/b2.tsv"
cmp_out=$("$here/secret-inventory.sh" compare "$work/a.tsv" "$work/b2.tsv")
check 'compare: differs detected' 'grep -qE $'"'"'^differs\tDB_PASSWORD\t'"'"' <<<"$cmp_out"'
check 'compare: same detected' 'grep -qE $'"'"'^same\tOPENAI_API_KEY\t'"'"' <<<"$cmp_out"'
check 'compare: one-host detected' 'grep -qE $'"'"'^one-host\tONLY_B_KEY\t'"'"' <<<"$cmp_out"'
check 'compare: dynamic detected' 'grep -qE $'"'"'^dynamic\tGH_TOKEN\t'"'"' <<<"$cmp_out"'
check 'compare: differs listed first' '[[ $(head -n1 <<<"$cmp_out" | cut -f1) == differs ]]'

# ---------- lab-secrets ----------
bin=$work/bin
mkdir -p "$bin"
log=$work/infisical.log
cat >"$bin/infisical" <<'EOF'
#!/usr/bin/env bash
# Fake infisical: log argv and the token env, emulate run/login/export.
printf 'ARGV:%s\n' "$*" >>"$FAKE_LOG"
printf 'TOKEN:%s\n' "${INFISICAL_TOKEN:-}" >>"$FAKE_LOG"
args=("$@")
for ((i = 0; i < ${#args[@]}; i++)); do
    case "${args[i]}" in
        login)
            printf 'UA:%s/%s\n' "${INFISICAL_UNIVERSAL_AUTH_CLIENT_ID:-}" "${INFISICAL_UNIVERSAL_AUTH_CLIENT_SECRET:-}" >>"$FAKE_LOG"
            echo tok-123; exit 0 ;;
        run)
            for ((j = i; j < ${#args[@]}; j++)); do
                if [[ ${args[j]} == -- ]]; then
                    export SHARED_ONE=s1 OVERRIDE=host
                    exec "${args[@]:j+1}"
                fi
            done ;;
        export)
            path=; fmt=
            for ((j = i; j < ${#args[@]}; j++)); do
                [[ ${args[j]} == --path ]] && path=${args[j+1]}
                [[ ${args[j]} == --format ]] && fmt=${args[j+1]}
            done
            if [[ $path == /shared ]]; then echo "export OVERRIDE='shared'"; echo "export SHARED_ONE='s1'"
            else echo "export OVERRIDE='host'"; fi
            exit 0 ;;
    esac
done
EOF
chmod +x "$bin/infisical"

ls_env() {
    env -u INFISICAL_TOKEN PATH="$bin:$PATH" FAKE_LOG="$log" HOME="$work/lshome" \
        XDG_CONFIG_HOME="$work/lshome/.config" XDG_RUNTIME_DIR="$work/run" \
        LAB_SECRETS_HOST=testhost "$here/lab-secrets" "$@"
}
mkdir -p "$work/lshome" "$work/run"

check 'help works without infisical' 'env PATH=/usr/bin:/bin "$here/lab-secrets" --help | grep -q Usage'
check 'paths shows user auth' '[[ $(ls_env paths) == "project=7d05619f-79b0-4947-a67f-04c731cc2b0d env=prod folders=/shared,/testhost auth=user" ]]'
check 'bad host rejected (exit 2)' '{ ls_env --host "../x" paths >/dev/null 2>&1; rc=$?; [[ $rc -eq 2 ]]; }'
: >"$log"
run_out=$(ls_env --env dev run -- sh -c 'echo "$SHARED_ONE/$OVERRIDE"')
check 'run injects env' '[[ $run_out == s1/host ]]'
check 'run passes env, project and both paths in order' 'grep -q -- "ARGV:--silent -l error secrets-manager run --projectId 7d05619f-79b0-4947-a67f-04c731cc2b0d --env dev --path /shared --path /testhost -- sh -c" "$log"'
check 'get prints merged value' '[[ $(ls_env get OVERRIDE) == host ]]'
check 'get missing name fails' '! ls_env get NOPE_NOT_SET 2>/dev/null'
check 'get rejects bad name' '! ls_env get "a;b" 2>/dev/null'
exp_out=$(ls_env export)
check 'export: host line after shared line' '[[ $(grep OVERRIDE <<<"$exp_out" | tail -n1) == "export OVERRIDE='"'"'host'"'"'" ]]'
check 'export evals to host override' '[[ $(eval "$exp_out"; echo "$OVERRIDE") == host ]]'

# machine identity
cfg=$work/lshome/.config/lab-secrets
mkdir -p "$cfg"
printf 'cid-1' >"$cfg/client-id"; printf 'csecret-xyz' >"$cfg/client-secret"
chmod 644 "$cfg/client-secret"
check 'world-readable client-secret refused' '! ls_env run -- true 2>/dev/null'
chmod 600 "$cfg/client-secret"
: >"$log"
check 'paths shows machine auth' 'ls_env paths | grep -q auth=machine'
ls_env run -- true
ls_env run -- true
check 'client secret never in argv' '! grep "^ARGV:" "$log" | grep -q csecret-xyz'
check 'client secret passed via env to login' 'grep -q "^UA:cid-1/csecret-xyz$" "$log"'
check 'token cached: one login for two calls' '[[ $(grep -c "^ARGV:.*login" "$log") -eq 1 ]]'
check 'token exported to run' 'grep -q "^TOKEN:tok-123$" "$log"'
check 'token cache file is private' '[[ $(ls -l "$work/run/lab-secrets-$(id -u)/token" | cut -c5-10) == ------ ]]'
: >"$log"
LAB_SECRETS_TOKEN_MINUTES=0 ls_env run -- true
check 'TOKEN_MINUTES=0 forces login' 'grep -q "^ARGV:.*login" "$log"'

printf '\n%s\n' "$([[ $fails -eq 0 ]] && echo 'all tests passed' || echo "$fails test(s) failed")"
exit $(( fails > 0 ))
