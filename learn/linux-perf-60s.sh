#!/usr/bin/env bash
# Run the Netflix "Linux Performance Analysis in 60,000 Milliseconds" checklist
# and report each command as a DuckDB table. Read-only. See ../duckdb-style.md.

set -euo pipefail

usage() {
    printf '%s\n' \
        'Usage: linux-perf-60s.sh [-n SAMPLES]' \
        'Run the ten first-minute Linux performance commands and show each one as a table.' \
        'The rolling commands (vmstat, mpstat, pidstat, iostat, sar) run together and take' \
        'SAMPLES one-second samples each. The default is 5; the range is 1 to 60.' \
        'mpstat, pidstat, iostat and sar come from sysstat: sudo ./install-shell-tools.sh' \
        'An incomplete report exits with status 1. A blocked dmesg is skipped, not a failure.' \
        'Invalid options exit with status 2.'
}

samples=5
while (( $# )); do
    case "$1" in
        -n|--samples)
            if (( $# < 2 )); then
                printf 'Missing value for %s\n' "$1" >&2; usage >&2; exit 2
            fi
            samples=$2
            shift
            ;;
        -h|--help) usage; exit 0 ;;
        *) printf 'Unknown argument: %s\n' "$1" >&2; usage >&2; exit 2 ;;
    esac
    shift
done

if [[ ! $samples =~ ^[0-9]+$ ]] || (( 10#$samples < 1 || 10#$samples > 60 )); then
    printf 'SAMPLES must be a whole number from 1 to 60: %s\n' "$samples" >&2
    exit 2
fi
samples=$((10#$samples))

if [[ "$(uname -s)" != Linux ]]; then
    printf 'linux-perf-60s: these commands need Linux\n' >&2
    exit 1
fi
# sudo resets PATH to secure_path, which hides a duckdb installed in the invoking
# user's ~/.local/bin. Look there too, after the system directories.
if ! command -v duckdb >/dev/null 2>&1 && (( EUID == 0 )) && [[ -n "${SUDO_USER:-}" ]]; then
    sudo_home=$(getent passwd "$SUDO_USER" | cut -d: -f6)
    if [[ -n "$sudo_home" && -x "$sudo_home/.local/bin/duckdb" ]]; then
        PATH="$PATH:$sudo_home/.local/bin"
    fi
fi
if ! command -v duckdb >/dev/null 2>&1; then
    printf 'linux-perf-60s: duckdb CLI is required\n' >&2
    if (( EUID == 0 )); then
        printf 'sudo hides your PATH. Try: sudo env PATH="$PATH" %s\n' "$0" >&2
    fi
    exit 1
fi

# C locale keeps decimal points; ISO keeps sysstat timestamps on a 24-hour clock.
export LC_ALL=C S_TIME_FORMAT=ISO TERM="${TERM:-dumb}"

script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)

# The commands the report runs, in article order, keyed by the name the SQL uses.
# The Collection table and the "Command:" lines are generated from these.
keys=(uptime nproc dmesg vmstat mpstat pidstat iostat free sar_dev sar_tcp top)
declare -A commands=(
    [uptime]='uptime'
    [nproc]='nproc'
    [dmesg]='dmesg | tail'
    [vmstat]="vmstat 1 $((samples + 1))"
    [mpstat]="mpstat -P ALL 1 $samples"
    [pidstat]="pidstat 1 $samples"
    [iostat]="iostat -xz 1 $((samples + 1))"
    [free]='free -m'
    [sar_dev]="sar -n DEV 1 $samples"
    [sar_tcp]="sar -n TCP,ETCP 1 $samples"
    [top]='top -b -n 2 -d 1 -w 512'
)
declare -A sections=(
    [uptime]=1 [nproc]=1 [dmesg]=2 [vmstat]=3 [mpstat]=4 [pidstat]=5
    [iostat]=6 [free]=7 [sar_dev]=8 [sar_tcp]=9 [top]=10
)
sysstat_keys=' mpstat pidstat iostat sar_dev sar_tcp '

workdir=$(mktemp -d)
trap 'rm -rf -- "$workdir"' EXIT

# Run every command in the background. Output and exit status land in files
# that DuckDB reads by a fixed glob.
for key in "${keys[@]}"; do
    (
        set +e
        bash -c "set -o pipefail; ${commands[$key]}" >"$workdir/$key.out" 2>&1 </dev/null
        printf '%s' "$?" >"$workdir/$key.status"
    ) &
done
wait

incomplete=false
missing_sysstat=false
for key in "${keys[@]}"; do
    code=$(<"$workdir/$key.status")
    if [[ "$key" == dmesg && "$code" != 0 ]]; then
        # Reading the kernel buffer often needs root; report it and carry on.
        printf 'dmesg skipped (exit %s): %s\n' "$code" "$(head -n 1 "$workdir/dmesg.out")" >&2
    elif [[ "$code" != 0 ]]; then
        incomplete=true
        if [[ "$code" == 127 && "$sysstat_keys" == *" $key "* ]]; then
            missing_sysstat=true
        fi
    fi
done
if "$missing_sysstat"; then
    printf 'sysstat is not installed. Run: sudo %s/../install-shell-tools.sh\n' "$script_dir" >&2
fi

# Rows for the Collection table, in the order of keys.
steps_sql() {
    local pos=0 key sysstat
    printf 'CREATE TABLE steps (pos INTEGER, name VARCHAR, section INTEGER, command VARCHAR, sysstat BOOLEAN);\n'
    for key in "${keys[@]}"; do
        pos=$((pos + 1))
        sysstat=false
        if [[ "$sysstat_keys" == *" $key "* ]]; then sysstat=true; fi
        printf "INSERT INTO steps VALUES (%d, '%s', %d, '%s', %s);\n" \
            "$pos" "$key" "${sections[$key]}" "${commands[$key]}" "$sysstat"
    done
}

# Print a "Command:" line from the commands that were run.
command_line() {
    local joined='' key
    for key in "$@"; do
        joined+="${joined:+; }${commands[$key]}"
    done
    printf ".print 'Command: %s'\n" "$joined"
}

# Print a sentence when a section's view has no rows. List mode without headers
# prints nothing for an empty result, so a section with data shows no note.
empty_note() {
    printf '%s\n' '.mode list' '.headers off' \
        "SELECT 'No $2 captured. See the Collection table.' WHERE NOT EXISTS (SELECT 1 FROM $1);" \
        '.headers on' '.mode box'
}

cd "$workdir"

if ! {
    printf 'CREATE TABLE settings AS SELECT %d AS samples;\n' "$samples"
    steps_sql

    cat <<'SQL'
CREATE TABLE probes AS
WITH f AS (
    SELECT regexp_extract(filename, '([a-z_]+)\.(out|status)$', ['name', 'kind']) AS k, content
    FROM read_text('*.*')
)
SELECT k.name AS name,
       max(content) FILTER (WHERE k.kind = 'out') AS output,
       try_cast(trim(max(content) FILTER (WHERE k.kind = 'status')) AS INTEGER) AS status
FROM f GROUP BY k.name;

CREATE TABLE cpus AS
SELECT try_cast(trim(output) AS INTEGER) AS n FROM probes WHERE name = 'nproc';

-- Look up a column by its header name. Missing columns give NULL.
CREATE MACRO txt(cols, vals, k) AS vals[list_position(cols, k)];
CREATE MACRO num(cols, vals, k) AS try_cast(vals[list_position(cols, k)] AS DOUBLE);
-- Average over the configured samples, counting a sample where a row is absent as 0.
CREATE MACRO per_sample(x) AS sum(x) / (SELECT samples FROM settings);
CREATE MACRO mib(x) AS format_bytes((x * 1048576)::BIGINT);

-- One row per output line. sysstat timestamps are dropped before splitting into words.
CREATE TABLE raw_lines AS
SELECT p.name, t.ord, trim(t.line) AS line, trim(t.line) = '' AS blank,
       regexp_split_to_array(
           regexp_replace(trim(t.line), '^\d\d:\d\d:\d\d(\s+[AP]M)?\s+', ''), '\s+') AS f
FROM probes p, unnest(string_split(p.output, chr(10))) WITH ORDINALITY AS t(line, ord);

-- Turn the table-shaped outputs into rows of (header list, value list). A header
-- line starts a group and a blank line ends it; the lines between are data rows.
-- The last column absorbs extra words (a command name); short rows pad with NULL.
CREATE TABLE parsed AS
WITH h AS (
    SELECT name, ord, f AS toks, blank,
           CASE
               WHEN name = 'vmstat' AND f[1] = 'r' AND list_contains(f, 'swpd') THEN f
               WHEN name = 'iostat' AND f[1] = 'Device' THEN f
               WHEN name = 'iostat' AND f[1] = 'avg-cpu:' THEN f[2:]
               WHEN name IN ('mpstat', 'pidstat', 'sar_dev', 'sar_tcp')
                    AND f[1] IN ('CPU', 'UID', 'USER', 'IFACE', 'active/s', 'atmptf/s') THEN f
               WHEN name = 'free' AND f[1] = 'total' THEN list_prepend('label', f)
               WHEN name = 'top' AND f[1] = 'PID' THEN f
           END AS raw_hdr
    FROM raw_lines
    WHERE name IN ('vmstat', 'mpstat', 'pidstat', 'iostat', 'free', 'sar_dev', 'sar_tcp', 'top')
      AND f[1] <> 'Average:'
), named AS (
    -- sysstat versions name two columns differently; use the newer names.
    SELECT *, string_split(replace(replace(array_to_string(raw_hdr, ' '),
                  'avgqu-sz', 'aqu-sz'), 'retrseg/s', 'retrans/s'), ' ') AS hdr
    FROM h
), gr AS (
    SELECT *, sum(CASE WHEN hdr IS NOT NULL OR blank THEN 1 ELSE 0 END)
                  OVER (PARTITION BY name ORDER BY ord) AS grp
    FROM named
), j AS (
    SELECT *, first_value(hdr) OVER (PARTITION BY name, grp ORDER BY ord) AS cols
    FROM gr
)
SELECT name, ord, grp, cols,
       CASE WHEN len(toks) > len(cols)
            THEN list_concat(toks[1:len(cols) - 1], [array_to_string(toks[len(cols):], ' ')])
            ELSE list_resize(toks, len(cols)) END AS vals
FROM j
WHERE hdr IS NULL AND NOT blank AND cols IS NOT NULL;

CREATE VIEW uptime_v AS
WITH u AS (
    SELECT trim(output) AS line,
           regexp_extract(trim(output), 'load averages?:\s*([0-9.]+),?\s+([0-9.]+),?\s+([0-9.]+)',
                          ['l1', 'l5', 'l15']) AS la
    FROM probes WHERE name = 'uptime'
)
SELECT regexp_extract(line, '\bup\s+(.*?),\s+\d+\s+users?', 1) AS up,
       try_cast(regexp_extract(line, '(\d+)\s+users?', 1) AS INTEGER) AS users,
       try_cast(la.l1 AS DOUBLE) AS l1, try_cast(la.l5 AS DOUBLE) AS l5,
       try_cast(la.l15 AS DOUBLE) AS l15, (SELECT n FROM cpus) AS cpus
FROM u;

CREATE VIEW dmesg_v AS
SELECT ord, line, trim(regexp_replace(line, '^\[\s*[0-9.]+\]', '')) AS msg
FROM raw_lines WHERE name = 'dmesg' AND NOT blank
ORDER BY ord DESC LIMIT 10;

CREATE VIEW vmstat_v AS
SELECT row_number() OVER (ORDER BY ord) - 1 AS sample,
       num(cols, vals, 'r') AS r, num(cols, vals, 'b') AS b,
       num(cols, vals, 'free') AS free_kib,
       num(cols, vals, 'si') AS si, num(cols, vals, 'so') AS so,
       num(cols, vals, 'bi') AS bi, num(cols, vals, 'bo') AS bo,
       num(cols, vals, 'us') AS us, num(cols, vals, 'sy') AS sy,
       num(cols, vals, 'id') AS idle, num(cols, vals, 'wa') AS wa, num(cols, vals, 'st') AS st
FROM parsed WHERE name = 'vmstat';

CREATE VIEW mpstat_v AS
SELECT vals[1] AS cpu,
       avg(num(cols, vals, '%usr')) AS usr, avg(num(cols, vals, '%sys')) AS sys,
       avg(num(cols, vals, '%iowait')) AS iowait, avg(num(cols, vals, '%soft')) AS soft,
       avg(num(cols, vals, '%steal')) AS steal, avg(num(cols, vals, '%idle')) AS idle
FROM parsed WHERE name = 'mpstat' AND cols[1] = 'CPU'
GROUP BY vals[1];

CREATE VIEW pidstat_v AS
SELECT txt(cols, vals, 'PID') AS pid, txt(cols, vals, 'Command') AS command,
       per_sample(num(cols, vals, '%usr')) AS usr,
       per_sample(num(cols, vals, '%system')) AS sys,
       per_sample(num(cols, vals, '%wait')) AS wait,
       per_sample(num(cols, vals, '%CPU')) AS cpu_pct,
       arg_max(txt(cols, vals, 'CPU'), ord) AS last_cpu
FROM parsed
WHERE name = 'pidstat' AND cols[1] = 'UID'
GROUP BY txt(cols, vals, 'PID'), txt(cols, vals, 'Command');

-- The first iostat report is the average since boot, so skip it. iostat -z hides
-- idle devices, which per_sample counts as 0.
CREATE VIEW iostat_v AS
WITH d AS (
    SELECT dense_rank() OVER (ORDER BY grp) AS blk, vals[1] AS device,
           num(cols, vals, 'r/s') AS r_s, num(cols, vals, 'w/s') AS w_s,
           num(cols, vals, 'rkB/s') AS rkb, num(cols, vals, 'wkB/s') AS wkb,
           num(cols, vals, 'aqu-sz') AS aqu, num(cols, vals, '%util') AS util,
           num(cols, vals, 'await') AS await_ms,
           num(cols, vals, 'r_await') AS r_await, num(cols, vals, 'w_await') AS w_await
    FROM parsed WHERE name = 'iostat' AND cols[1] = 'Device'
)
SELECT device,
       per_sample(r_s) AS r_s, per_sample(w_s) AS w_s,
       per_sample(rkb) AS rkb, per_sample(wkb) AS wkb,
       -- Older iostat prints await; newer prints only r_await and w_await. Weight by I/O count.
       coalesce(sum(await_ms * (r_s + w_s)), sum(r_await * r_s + w_await * w_s))
           / nullif(sum(r_s + w_s), 0) AS await_ms,
       per_sample(aqu) AS aqu, per_sample(util) AS util
FROM d WHERE blk > 1 GROUP BY device;

-- Older free prints buffers and cached instead of buff/cache and available.
CREATE VIEW free_v AS
SELECT rtrim(vals[1], ':') AS resource,
       num(cols, vals, 'total') AS total_mib, num(cols, vals, 'used') AS used_mib,
       num(cols, vals, 'free') AS free_mib, num(cols, vals, 'shared') AS shared_mib,
       CASE WHEN list_contains(cols, 'buff/cache') THEN num(cols, vals, 'buff/cache')
            ELSE num(cols, vals, 'buffers') + num(cols, vals, 'cached') END AS cache_mib,
       CASE WHEN list_contains(cols, 'available') THEN num(cols, vals, 'available')
            ELSE num(cols, vals, 'free') + num(cols, vals, 'buffers') + num(cols, vals, 'cached')
       END AS avail_mib
FROM parsed WHERE name = 'free' AND vals[1] IN ('Mem:', 'Swap:');

CREATE VIEW sar_dev_v AS
SELECT vals[1] AS iface,
       avg(num(cols, vals, 'rxpck/s')) AS rxpck, avg(num(cols, vals, 'txpck/s')) AS txpck,
       avg(num(cols, vals, 'rxkB/s')) AS rxkb, avg(num(cols, vals, 'txkB/s')) AS txkb,
       avg(num(cols, vals, '%ifutil')) AS ifutil
FROM parsed WHERE name = 'sar_dev' AND cols[1] = 'IFACE'
GROUP BY vals[1];

-- TCP and ETCP rows have different headers; each metric is NULL in the other kind.
CREATE VIEW sar_tcp_v AS
SELECT avg(num(cols, vals, 'active/s')) AS active, avg(num(cols, vals, 'passive/s')) AS passive,
       avg(num(cols, vals, 'iseg/s')) AS iseg, avg(num(cols, vals, 'oseg/s')) AS oseg,
       avg(num(cols, vals, 'atmptf/s')) AS atmptf, avg(num(cols, vals, 'estres/s')) AS estres,
       avg(num(cols, vals, 'retrans/s')) AS retrans, avg(num(cols, vals, 'isegerr/s')) AS isegerr,
       avg(num(cols, vals, 'orsts/s')) AS orsts
FROM parsed WHERE name = 'sar_tcp' HAVING count(*) > 0;

-- top ran two iterations; the second one measures a full interval.
CREATE VIEW top_procs AS
SELECT ord, txt(cols, vals, 'PID') AS pid, txt(cols, vals, 'USER') AS usr, txt(cols, vals, 'S') AS state,
       num(cols, vals, '%CPU') AS cpu_pct, num(cols, vals, '%MEM') AS mem_pct,
       txt(cols, vals, 'RES') AS res, txt(cols, vals, 'TIME+') AS cpu_time,
       txt(cols, vals, 'COMMAND') AS command
FROM parsed
WHERE name = 'top' AND grp = (SELECT max(grp) FROM parsed WHERE name = 'top');

CREATE VIEW top_summary AS
WITH s AS (
    SELECT arg_max(line, ord) FILTER (WHERE starts_with(line, 'Tasks:')) AS t,
           arg_max(line, ord) FILTER (WHERE starts_with(line, '%Cpu')) AS c
    FROM raw_lines WHERE name = 'top'
)
SELECT try_cast(regexp_extract(t, '(\d+)\s+total', 1) AS INTEGER) AS total,
       try_cast(regexp_extract(t, '(\d+)\s+running', 1) AS INTEGER) AS running,
       try_cast(regexp_extract(t, '(\d+)\s+sleeping', 1) AS INTEGER) AS sleeping,
       try_cast(regexp_extract(t, '(\d+)\s+stopped', 1) AS INTEGER) AS stopped,
       try_cast(regexp_extract(t, '(\d+)\s+zombie', 1) AS INTEGER) AS zombie,
       try_cast(regexp_extract(c, '([0-9.]+)\s*us', 1) AS DOUBLE) AS us,
       try_cast(regexp_extract(c, '([0-9.]+)\s*sy', 1) AS DOUBLE) AS sy,
       try_cast(regexp_extract(c, '([0-9.]+)\s*id', 1) AS DOUBLE) AS idle,
       try_cast(regexp_extract(c, '([0-9.]+)\s*wa', 1) AS DOUBLE) AS wa,
       try_cast(regexp_extract(c, '([0-9.]+)\s*st', 1) AS DOUBLE) AS st
FROM s WHERE t IS NOT NULL OR c IS NOT NULL;

.print 'Linux performance analysis in 60,000 milliseconds'
.print 'The first-minute checklist from the Netflix performance team, run on this host.'
.print 'Look for errors and saturation first, then utilization. Saturation is a resource'
.print 'with more load than it can handle, shown as a queue length or time spent waiting.'
.print 'The rolling commands ran together over the same window. Dashes mark missing values.'

.print ''
.print 'Collection'
.print 'Each command ran once and its output was parsed below. Sections follow the article order.'
.print 'Columns:'
.print '  Section  Position of the command in the article checklist.'
.print '  Tool     The program that ran.'
.print '  Result   ok, not installed, failed (non-zero exit status), skipped, or no result.'
.print '           dmesg is skipped when it cannot read the kernel buffer, often without root.'
.print '  Exit     The exit status of the command.'
.print '  Lines    Lines of output captured.'
.print '  Fix      What to do when the result is not ok.'
SELECT s.section AS "Section", regexp_extract(s.command, '^(sar -n \S+|\S+)') AS "Tool",
       CASE WHEN p.status = 0 THEN 'ok' WHEN s.name = 'dmesg' THEN 'skipped' WHEN p.status = 127 THEN 'not installed'
            WHEN p.status IS NULL THEN 'no result' ELSE 'failed' END AS "Result",
       p.status AS "Exit",
       array_length(string_split(rtrim(p.output, chr(10)), chr(10))) * (p.output <> '')::INTEGER AS "Lines",
       CASE WHEN p.status = 127 AND s.sysstat THEN 'Install sysstat: sudo ./install-shell-tools.sh'
            WHEN s.name = 'dmesg' AND p.status <> 0 THEN 'sudo sysctl kernel.dmesg_restrict=0, or run with sudo'
            WHEN p.status <> 0 THEN 'See the section below for the error text'
       END AS "Fix"
FROM steps s LEFT JOIN probes p USING (name)
ORDER BY s.pos;

.print ''
.print '1. Load averages'
.print 'Load averages count tasks that want to run: on CPU, or blocked in uninterruptible'
.print 'I/O (usually disk). They are exponentially damped averages over 1, 5 and 15 minutes.'
.print 'This shows demand but not its cause, so it is worth only a quick look.'
.print 'Helps with: judging if the host is busy and whether load is rising or falling, so you'
.print 'know whether to dig into CPU next or whether you logged in after the problem passed.'
.print 'Columns:'
.print '  Up              Time since boot.'
.print '  Users           Logged-in sessions.'
.print '  Load 1m/5m/15m  Load averages over those windows.'
.print '  CPUs            Logical CPUs from nproc.'
.print '  1m load / CPU   1-minute load divided by CPUs. Above 1 means more tasks than CPUs.'
.print '  Trend           rising if 1m is over 1.2x the 15m value, falling if under 0.8x, else steady.'
SQL
    command_line uptime nproc
    cat <<'SQL'
SELECT up AS "Up", users AS "Users", l1 AS "Load 1m", l5 AS "Load 5m", l15 AS "Load 15m",
       cpus AS "CPUs", round(l1 / nullif(cpus, 0), 2) AS "1m load / CPU",
       CASE WHEN l1 > 1.2 * l15 THEN 'rising' WHEN l1 < 0.8 * l15 THEN 'falling' ELSE 'steady' END AS "Trend"
FROM uptime_v;

.print ''
.print '2. Kernel messages'
.print 'The last 10 lines of the kernel ring buffer. Kernel errors can explain a slowdown directly.'
.print 'Helps with: finding kernel-reported causes such as OOM kills, dropped TCP connections,'
.print 'disk errors and hung tasks, which are quick to confirm and easy to miss.'
.print 'Reading the buffer can need root. If it is blocked, the section is skipped and the error'
.print 'text appears as the message; it does not count as a failure. To read it without running'
.print 'the whole report as root: sudo sysctl kernel.dmesg_restrict=0 (lasts until reboot).'
.print 'Columns:'
.print '  #               Line number within the 10 lines.'
.print '  Kernel time (s) Seconds since boot when the kernel logged the message.'
.print '  Flag            memory, network, disk or system when the message matches a known problem.'
.print '  Message         The message, cut to 110 characters.'
SQL
    command_line dmesg
    cat <<'SQL'
SELECT row_number() OVER (ORDER BY ord) AS "#",
       try_cast(regexp_extract(line, '^\[\s*([0-9.]+)\]', 1) AS DOUBLE) AS "Kernel time (s)",
       CASE WHEN regexp_matches(line, '(?i)oom|out of memory|killed process') THEN 'memory'
            WHEN regexp_matches(line, '(?i)syn flooding|conntrack.*full|dropping request|link is down') THEN 'network'
            WHEN regexp_matches(line, '(?i)i/o error|blk_update_request|ext4-fs error|xfs.*(error|corrupt)|nvme.*(timeout|reset)|ata[0-9]+.*(error|failed)') THEN 'disk'
            WHEN regexp_matches(line, '(?i)hung task|blocked for more than|segfault|call trace|machine check|throttl') THEN 'system'
       END AS "Flag",
       CASE WHEN length(msg) > 110 THEN substr(msg, 1, 107) || '...' ELSE msg END AS "Message"
FROM dmesg_v ORDER BY ord;
SQL
    empty_note dmesg_v 'kernel messages'
    cat <<'SQL'

.print ''
.print '3. Virtual memory and CPU summary'
.print 'vmstat prints one summary line per second. The first line averages since boot, so it'
.print 'is labelled and kept apart from the live samples; the average row covers live samples only.'
.print 'Helps with: telling CPU saturation (r above the CPU count) from memory pressure (si/so)'
.print 'from disk waits (wa), and seeing whether CPU time is user work or kernel work.'
.print 'Columns:'
.print '  r         Tasks running or waiting for a CPU.'
.print '  b         Tasks blocked in uninterruptible sleep, usually disk I/O.'
.print '  Free      Free memory. The free section explains cache.'
.print '  si, so    Memory swapped in and out per second. Non-zero means memory pressure.'
.print '  bi, bo    Blocks read from and written to devices per second.'
.print '  us, sy    CPU percent in user code and kernel code. sy over 20 may mean inefficient I/O handling.'
.print '  id, wa    CPU percent idle, and idle while waiting on I/O. A steady wa points at disk.'
.print '  st        CPU percent stolen by other guests on a virtual machine.'
.print '  r > CPUs  yes when r exceeds the CPU count, which is CPU saturation.'
SQL
    command_line vmstat nproc
    cat <<'SQL'
WITH v AS (
    SELECT sample AS k,
           CASE WHEN sample = 0 THEN 'since boot' ELSE 'sample ' || sample END AS lbl,
           r, b, free_kib, si, so, bi, bo, us, sy, idle, wa, st
    FROM vmstat_v
    UNION ALL
    SELECT 1000, 'average', avg(r), avg(b), avg(free_kib), avg(si), avg(so), avg(bi), avg(bo),
           avg(us), avg(sy), avg(idle), avg(wa), avg(st)
    FROM vmstat_v WHERE sample > 0 HAVING count(*) > 0
)
SELECT lbl AS "Row", round(r)::BIGINT AS "r", round(b)::BIGINT AS "b",
       format_bytes((free_kib * 1024)::BIGINT) AS "Free",
       round(si)::BIGINT AS "si", round(so)::BIGINT AS "so",
       round(bi)::BIGINT AS "bi", round(bo)::BIGINT AS "bo",
       round(us)::BIGINT AS "us", round(sy)::BIGINT AS "sy", round(idle)::BIGINT AS "id",
       round(wa)::BIGINT AS "wa", round(st)::BIGINT AS "st",
       CASE WHEN r > (SELECT n FROM cpus) THEN 'yes' ELSE 'no' END AS "r > CPUs"
FROM v ORDER BY k;
SQL
    empty_note vmstat_v 'vmstat samples'
    cat <<'SQL'

.print ''
.print '4. Per-CPU time'
.print 'mpstat splits CPU time by CPU, averaged over the samples. Rows are the all-CPU average'
.print 'and the 10 busiest CPUs.'
.print 'Helps with: spotting imbalance. One hot CPU while the rest idle suggests a single-threaded'
.print 'application; high %soft or %steal points at network interrupts or a noisy neighbour.'
.print 'Columns (percent of time):'
.print '  CPU       all, or the CPU number.'
.print '  %usr, %sys  User code and kernel code.'
.print '  %iowait   Idle while waiting on I/O.'
.print '  %soft     Servicing software interrupts, such as network packets.'
.print '  %steal    Taken by other guests on a virtual machine.'
.print '  %idle     Idle and not waiting on I/O.'
.print '  Busy %    100 minus %idle minus %iowait.'
.print '  vs all    Busy % minus the all-CPU Busy %. Large values show imbalance.'
SQL
    command_line mpstat
    cat <<'SQL'
WITH a AS (
    SELECT cpu, usr, sys, iowait, soft, steal, idle, 100 - idle - coalesce(iowait, 0) AS busy FROM mpstat_v
), ranked AS (
    SELECT *, row_number() OVER (PARTITION BY cpu <> 'all' ORDER BY busy DESC) AS rk FROM a
)
SELECT cpu AS "CPU", round(usr, 1) AS "%usr", round(sys, 1) AS "%sys", round(iowait, 1) AS "%iowait",
       round(soft, 1) AS "%soft", round(steal, 1) AS "%steal", round(idle, 1) AS "%idle",
       round(busy, 1) AS "Busy %",
       round(busy - (SELECT busy FROM a WHERE cpu = 'all'), 1) AS "vs all"
FROM ranked WHERE rk <= 10
ORDER BY cpu <> 'all', busy DESC;
SQL
    empty_note mpstat_v 'mpstat samples'
    cat <<'SQL'

.print ''
.print '5. Busiest processes'
.print 'pidstat reports CPU use per process each second. This table averages the samples for'
.print 'the 10 processes with the highest CPU use; a process that was idle in a sample counts as 0.'
.print 'Helps with: naming the processes behind the CPU use seen in vmstat and mpstat.'
.print 'Columns:'
.print '  PID, Command  Process id and name.'
.print '  %usr, %system CPU percent in user code and kernel code.'
.print '  %wait         CPU percent spent waiting for a CPU to run on.'
.print '  %CPU          Total CPU percent. It sums across CPUs, so 400 means four CPUs fully used.'
.print '  CPUs used     %CPU divided by 100.'
.print '  Last CPU      The CPU the process last ran on.'
SQL
    command_line pidstat
    cat <<'SQL'
SELECT pid AS "PID", command AS "Command", round(usr, 1) AS "%usr", round(sys, 1) AS "%system",
       round(wait, 1) AS "%wait", round(cpu_pct, 1) AS "%CPU", round(cpu_pct / 100, 2) AS "CPUs used",
       last_cpu AS "Last CPU"
FROM pidstat_v ORDER BY cpu_pct DESC, pid LIMIT 10;
SQL
    empty_note pidstat_v 'pidstat samples'
    cat <<'SQL'

.print ''
.print '6. Block devices'
.print 'iostat shows the load on each disk and how it responded, averaged over the samples after'
.print 'the since-boot report. Idle devices are hidden. Rows are the 10 devices with the highest %util.'
.print 'Helps with: separating a disk that is overloaded (high await, queue or %util) from one that'
.print 'is simply busy, and describing the workload applied.'
.print 'Columns:'
.print '  Device    Block device name.'
.print '  r/s, w/s  Reads and writes completed per second.'
.print '  rkB/s, wkB/s  Kilobytes read and written per second.'
.print '  await (ms)  Average time per I/O, queued plus serviced. This is the delay applications see.'
.print '  Queue     Average requests in flight. Above 1 can mean saturation.'
.print '  %util     Share of time the device was busy. Above 60 usually hurts; near 100 is saturation.'
.print '  Flag      util>60% or queue>1 when a rule above is met. Virtual devices can run in parallel.'
SQL
    command_line iostat
    cat <<'SQL'
SELECT device AS "Device", round(r_s, 1) AS "r/s", round(w_s, 1) AS "w/s",
       round(rkb, 1) AS "rkB/s", round(wkb, 1) AS "wkB/s", round(await_ms, 2) AS "await (ms)",
       round(aqu, 2) AS "Queue", round(util, 1) AS "%util",
       nullif(concat_ws(', ', CASE WHEN util > 60 THEN 'util>60%' END,
                              CASE WHEN aqu > 1 THEN 'queue>1' END), '') AS "Flag"
FROM iostat_v ORDER BY util DESC NULLS LAST, device LIMIT 10;
SQL
    empty_note iostat_v 'active devices'
    cat <<'SQL'

.print ''
.print '7. Memory'
.print 'free shows RAM and swap in mebibytes. Linux fills spare RAM with caches and gives it'
.print 'back when applications ask, so Available is the number to read, not Free.'
.print 'Helps with: confirming memory is not exhausted and that caches are not near zero, since'
.print 'a tiny cache means more disk I/O (confirm with iostat).'
.print 'Columns:'
.print '  Resource    RAM or swap.'
.print '  Total, Used, Free  Size, in use, and unused.'
.print '  Shared      Memory shared between processes, such as tmpfs.'
.print '  Buff/cache  Buffer cache for block devices plus the file page cache.'
.print '  Available   Memory applications can claim without swapping.'
.print '  Available % Available divided by Total.'
SQL
    command_line free
    cat <<'SQL'
SELECT CASE resource WHEN 'Mem' THEN 'RAM' ELSE resource END AS "Resource",
       mib(total_mib) AS "Total", mib(used_mib) AS "Used", mib(free_mib) AS "Free",
       mib(shared_mib) AS "Shared", mib(cache_mib) AS "Buff/cache", mib(avail_mib) AS "Available",
       printf('%.0f%%', 100 * avail_mib / nullif(total_mib, 0)) AS "Available %"
FROM free_v ORDER BY resource;
SQL
    empty_note free_v 'memory data'
    cat <<'SQL'

.print ''
.print '8. Network interfaces'
.print 'sar -n DEV reports traffic per interface, averaged over the samples. Rows are the 10'
.print 'interfaces with the most traffic. Megabits use decimal units (kB/s x 8 / 1000).'
.print 'Helps with: seeing the network workload and whether any interface nears its link limit.'
.print 'Columns:'
.print '  Interface     Network interface name.'
.print '  rx pkt/s, tx pkt/s  Packets received and sent per second.'
.print '  rx Mbit/s, tx Mbit/s  Data received and sent, in megabits per second.'
.print '  %ifutil       Utilization of the busier direction. Some kernels and drivers report 0 here.'
SQL
    command_line sar_dev
    cat <<'SQL'
SELECT iface AS "Interface", round(rxpck, 1) AS "rx pkt/s", round(txpck, 1) AS "tx pkt/s",
       round(rxkb * 8 / 1000, 2) AS "rx Mbit/s", round(txkb * 8 / 1000, 2) AS "tx Mbit/s",
       round(ifutil, 2) AS "%ifutil"
FROM sar_dev_v ORDER BY rxkb + txkb DESC, iface LIMIT 10;
SQL
    empty_note sar_dev_v 'interface data'
    cat <<'SQL'

.print ''
.print '9. TCP'
.print 'sar -n TCP,ETCP summarizes TCP connection and error rates, averaged over the samples.'
.print 'Helps with: measuring load as connections per second, and spotting retransmits, which'
.print 'point at an unreliable network or an overloaded server dropping packets.'
.print 'Columns (per second unless noted):'
.print '  active   Connections this host opened, such as connect() calls.'
.print '  passive  Connections this host accepted from others.'
.print '  in seg, out seg  TCP segments received and sent.'
.print '  retrans  Segments retransmitted.'
.print '  retrans %  retrans divided by out seg, as a percent.'
.print '  failed   Failed connection attempts.'
.print '  resets   Connections reset from an established state.'
.print '  in errors  Segments received with errors.'
.print '  out resets Reset segments sent.'
SQL
    command_line sar_tcp
    cat <<'SQL'
SELECT round(active, 2) AS "active", round(passive, 2) AS "passive",
       round(iseg, 1) AS "in seg", round(oseg, 1) AS "out seg",
       round(retrans, 2) AS "retrans", round(100 * retrans / nullif(oseg, 0), 3) AS "retrans %",
       round(atmptf, 2) AS "failed", round(estres, 2) AS "resets",
       round(isegerr, 2) AS "in errors", round(orsts, 2) AS "out resets"
FROM sar_tcp_v;
SQL
    empty_note sar_tcp_v 'TCP data'
    cat <<'SQL'

.print ''
.print '10. Task and CPU totals (top)'
.print 'top is a cross-check on the earlier commands, taken over a one-second interval.'
.print 'Helps with: noticing if anything differs wildly from the earlier sections, which would'
.print 'mean the load varies over time. It cannot show patterns over time itself.'
.print 'Columns:'
.print '  Tasks total, running, sleeping, stopped, zombie  Task counts by state.'
.print '  us, sy, id, wa, st  CPU percent in user code, kernel code, idle, I/O wait and stolen time.'
SQL
    command_line top
    cat <<'SQL'
SELECT total AS "Tasks", running AS "running", sleeping AS "sleeping", stopped AS "stopped",
       zombie AS "zombie", us AS "us", sy AS "sy", idle AS "id", wa AS "wa", st AS "st"
FROM top_summary;
SQL
    empty_note top_summary 'top summary'
    cat <<'SQL'

.print ''
.print '10. Heaviest processes (top)'
.print 'The first 10 processes in top, which sorts by CPU use.'
.print 'Helps with: a second opinion on which process is using the CPU and memory.'
.print 'Columns:'
.print '  PID, User, Command  Process id, owner and name.'
.print '  State     R running, S sleeping, D uninterruptible sleep, Z zombie.'
.print '  %CPU      CPU percent. It sums across CPUs, so 300 means three CPUs fully used.'
.print '  %MEM      Share of physical memory used.'
.print '  RES       Resident memory in KiB, or with a unit suffix such as m (MiB) or g (GiB).'
.print '  CPU time  Total CPU time the process has used.'
SQL
    command_line top
    cat <<'SQL'
SELECT pid AS "PID", usr AS "User", state AS "State", cpu_pct AS "%CPU", mem_pct AS "%MEM",
       res AS "RES", cpu_time AS "CPU time", command AS "Command"
FROM top_procs ORDER BY ord LIMIT 10;
SQL
    empty_note top_procs 'top processes'
} | duckdb -batch -bail -init /dev/null -box -nullvalue '-' :memory:; then
    printf 'linux-perf-60s: report failed\n' >&2
    exit 1
fi

if "$incomplete"; then
    exit 1
fi
