#!/usr/bin/env bash
# secret-inventory.sh: find credential-looking variables on this machine and
# print salted fingerprints, never values, so copies on different machines
# can be compared. Bash 3.2 compatible (macOS /bin/bash).

set -euo pipefail

prog=secret-inventory.sh

usage() {
    cat <<'EOF'
Usage:
  secret-inventory.sh [scan] [--all-names] [PATH ...]
  secret-inventory.sh compare FILE ...

scan (default) prints TSV: host, name, fingerprint, source:line.
  It reads shell startup files, ~/.config/lab-shell, every file in ~/.secrets
  (a file with no NAME=value lines is fingerprinted whole as file:<name>),
  systemd user unit
  Environment= lines and their EnvironmentFile= files, and .env-style files
  under ~/Software and ~/AI. PATH arguments add files or directories.
  Only names that look like credentials are reported (KEY, TOKEN, SECRET,
  PASS, CREDENTIAL, AUTH, PRIVATE, DSN); --all-names reports every name.

  The fingerprint is the first 12 hex digits of SHA-256(salt, NUL, value).
  Type the same salt on every machine, or set LAB_INVENTORY_SALT. The salt
  is not stored; it stops anyone from guessing short values from the output.
  Values built at runtime ($VAR, $(cmd), `cmd`) show as "dynamic".

compare reads scan outputs from several machines and prints, per name:
  differs | same | one-host | dynamic, then host=fingerprint for each copy.

Environment: LAB_SECRETS_HOST overrides the host label (default: short hostname).
EOF
}

die() { printf '%s: %s\n' "$prog" "$1" >&2; exit "${2:-1}"; }

compare() {
    (( $# )) || die 'compare needs at least one FILE' 2
    awk -F '\t' '
        $1 == "host" { next }
        NF >= 4 {
            key = $2 SUBSEP $1 SUBSEP $3
            if (key in seen) next
            seen[key] = 1
            names[$2] = 1
            copies[$2] = copies[$2] " " $1 "=" $3
            hosts[$2, $1] = 1
            if ($3 == "dynamic") dyn[$2] = 1
            else if (!(($2, $3) in fps)) { fps[$2, $3] = 1; nfp[$2]++ }
        }
        END {
            for (n in names) {
                nh = 0
                for (k in hosts) { split(k, parts, SUBSEP); if (parts[1] == n) nh++ }
                if (nfp[n] > 1) s = "differs"
                else if (n in dyn) s = "dynamic"
                else if (nh == 1) s = "one-host"
                else s = "same"
                printf "%s\t%s\t%s\n", s, n, substr(copies[n], 2)
            }
        }' "$@" | sort -t "$(printf '\t')" -k1,1 -k2,2 |
        awk -F '\t' 'BEGIN { order["differs"]=0; order["dynamic"]=1; order["one-host"]=2; order["same"]=3 }
                     { print order[$1] "\t" $0 }' | sort -s -n -k1,1 | cut -f2-
}

hash_tool=
fingerprint() {
    if [[ $3 == dynamic ]]; then printf 'dynamic'; return; fi
    printf '%s\0%s' "$1" "$2" | $hash_tool | cut -c1-12
}

all_names=false
cred_re='(KEY|TOKEN|SECRET|PASS|CREDENTIAL|AUTH|PRIVATE|DSN)'
assign_re='^[[:space:]]*(export[[:space:]]+)?([A-Za-z_][A-Za-z0-9_]*)=(.*)$'
host=
salt=

# Parse an assignment's right-hand side into pv_value and pv_kind
# (static or dynamic). Handles 'single', "double" and bare values.
pv_value=
pv_kind=
parse_value() {
    local raw=$1
    pv_kind=static
    case "$raw" in
        \'*)
            pv_value=${raw#\'}; pv_value=${pv_value%%\'*} ;;
        \"*)
            pv_value=${raw#\"}; pv_value=${pv_value%%\"*}
            case "$pv_value" in *'$'*|*'`'*) pv_kind=dynamic ;; esac ;;
        *)
            pv_value=${raw%%[[:space:]]#*}; pv_value=${pv_value%%[[:space:]]*}
            case "$pv_value" in *'$'*|*'`'*) pv_kind=dynamic ;; esac ;;
    esac
}

emit() { # name raw-value source
    local name=$1
    if [[ $all_names == false ]] && ! [[ $name =~ $cred_re ]]; then return 0; fi
    parse_value "$2"
    [[ -n $pv_value || $pv_kind == dynamic ]] || return 0
    printf '%s\t%s\t%s\t%s\n' "$host" "$name" "$(fingerprint "$salt" "$pv_value" "$pv_kind")" "$3"
}

scan_assignments() { # file
    local file=$1 line n=0
    [[ -f $file && -r $file ]] || return 0
    while IFS= read -r line || [[ -n $line ]]; do
        n=$((n + 1))
        if [[ $line =~ $assign_re ]]; then
            emit "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}" "$file:$n"
        fi
    done <"$file"
}

# Files in a secrets directory: scan assignments; if a file has none,
# fingerprint its whole content (trailing newlines trimmed) as file:<basename>.
scan_secret_file() { # file
    local file=$1 content
    [[ -f $file && -r $file ]] || return 0
    if grep -qE "$assign_re" "$file"; then
        scan_assignments "$file"
    else
        content=$(<"$file")
        [[ -n $content ]] || return 0
        printf '%s\t%s\t%s\t%s\n' "$host" "file:${file##*/}" "$(fingerprint "$salt" "$content" static)" "$file"
    fi
}

# systemd: Environment=A=b "C=d e" and EnvironmentFile=-/path
scan_unit() { # file
    local file=$1 line n=0 rest item envfile
    while IFS= read -r line || [[ -n $line ]]; do
        n=$((n + 1))
        case "$line" in
            Environment=*)
                rest=${line#Environment=}
                while [[ -n $rest ]]; do
                    rest=${rest#"${rest%%[![:space:]]*}"}
                    [[ -n $rest ]] || break
                    if [[ $rest == \"* ]]; then
                        rest=${rest#\"}; item=${rest%%\"*}; rest=${rest#*\"}
                        [[ $rest == "$item" ]] && rest=
                    else
                        item=${rest%%[[:space:]]*}; rest=${rest#"$item"}
                    fi
                    [[ $item == *=* ]] && emit "${item%%=*}" "'${item#*=}'" "$file:$n"
                done ;;
            EnvironmentFile=*)
                envfile=${line#EnvironmentFile=}; envfile=${envfile#-}
                envfile=${envfile/#\~/$HOME}
                scan_assignments "$envfile" ;;
        esac
    done <"$file"
}

find_env_files() { # root...
    local root
    for root in "$@"; do
        [[ -d $root ]] || continue
        find "$root" \( -name node_modules -o -name .git -o -name vendor -o -name target \) -prune -o \
            -type f \( -name '.env' -o -name '.env.*' -o -name '*.env' -o -name '.envrc' \) \
            ! -name '*.example' ! -name '*.sample' ! -name '*.template' -print 2>/dev/null
    done
}

scan() {
    local paths=() f
    while (( $# )); do
        case "$1" in
            --all-names) all_names=true ;;
            -h|--help) usage; exit 0 ;;
            --) shift; paths+=("$@"); break ;;
            -*) usage >&2; die "unknown option: $1" 2 ;;
            *) paths+=("$1") ;;
        esac
        shift
    done

    if command -v sha256sum >/dev/null 2>&1; then hash_tool=sha256sum
    elif command -v shasum >/dev/null 2>&1; then hash_tool='shasum -a 256'
    else die 'need sha256sum or shasum'; fi

    host=${LAB_SECRETS_HOST:-$(hostname -s 2>/dev/null || hostname)}
    salt=${LAB_INVENTORY_SALT:-}
    if [[ -z $salt ]]; then
        [[ -r /dev/tty ]] || die 'set LAB_INVENTORY_SALT or run from a terminal' 2
        printf 'Inventory salt (use the same on every machine): ' >/dev/tty
        IFS= read -rs salt </dev/tty
        printf '\n' >/dev/tty
        [[ -n $salt ]] || die 'empty salt' 2
    fi

    printf 'host\tname\tfingerprint\tsource\n'
    for f in "$HOME/.zshrc" "$HOME/.zshenv" "$HOME/.zprofile" "$HOME/.profile" \
             "$HOME/.bashrc" "$HOME/.bash_profile"; do
        scan_assignments "$f"
    done
    if [[ -d $HOME/.config/lab-shell ]]; then
        while IFS= read -r f; do scan_assignments "$f"; done < <(find "$HOME/.config/lab-shell" -type f 2>/dev/null)
    fi
    if [[ -d $HOME/.secrets ]]; then
        while IFS= read -r f; do scan_secret_file "$f"; done < <(find "$HOME/.secrets" -type f 2>/dev/null | sort)
    fi
    if [[ -d $HOME/.config/systemd/user ]]; then
        while IFS= read -r f; do scan_unit "$f"; done < <(find "$HOME/.config/systemd/user" -maxdepth 1 -type f -name '*.service' 2>/dev/null)
    fi
    while IFS= read -r f; do scan_assignments "$f"; done < <(find_env_files "$HOME/Software" "$HOME/AI")
    if (( ${#paths[@]} )); then
        for f in "${paths[@]}"; do
            if [[ -d $f ]]; then
                while IFS= read -r g; do scan_assignments "$g"; done < <(find_env_files "$f")
            elif [[ -f $f ]]; then
                scan_assignments "$f"
            else
                printf '%s: skipping missing path %s\n' "$prog" "$f" >&2
            fi
        done
    fi
}

case "${1:-scan}" in
    compare) shift; compare "$@" ;;
    scan) (( $# )) && shift; scan "$@" ;;
    -h|--help) usage ;;
    *) scan "$@" ;;
esac
