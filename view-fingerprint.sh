#!/bin/sh
# Collect live probes and report them with DuckDB. See duckdb-style.md.
if ! command -v duckdb >/dev/null 2>&1; then
  printf 'view-fingerprint: duckdb CLI is required\n' >&2
  exit 1
fi

export LC_ALL=C
parent_pid=$PPID
uid=$(id -u)
groups=$(id -Gn)
account=$(getent passwd "$uid")
docker_group=$(getent group docker)

if [ "$uid" -eq 0 ]; then
  sudo_status='Session already runs as root'
elif ! command -v sudo >/dev/null 2>&1; then
  sudo_status='sudo is not installed'
elif sudo -n true 2>/dev/null; then
  sudo_status='Available now through policy or a cached credential'
else
  sudo_status='Unavailable without a password prompt'
fi

# Table names and field labels are fixed by this script. Quote collected values
# as SQL literals so apostrophes and embedded line breaks stay inside the value.
insert_row() {
  table=$1
  shift
  printf 'INSERT INTO %s VALUES (' "$table"
  separator=
  for value do
    printf "%s'%s'" "$separator" "$(printf '%s' "$value" | sed "s/'/''/g")"
    separator=', '
  done
  printf ');\n'
}

{
  cat <<'SQL'
CREATE TABLE facts (section VARCHAR, position INTEGER, label VARCHAR, value VARCHAR);
CREATE TABLE tools (name VARCHAR, path VARCHAR, version VARCHAR);
CREATE TABLE probes (name VARCHAR PRIMARY KEY, output VARCHAR);
SQL

  insert_row facts session 1 'User' "$(id -un)"
  insert_row facts session 2 'User ID' "$uid"
  insert_row facts session 3 'Primary group' "$(id -gn) ($(id -g))"
  insert_row facts session 4 'Environment home' "$HOME"
  insert_row facts session 5 'Account home' "$(printf '%s\n' "$account" | cut -d: -f6)"
  insert_row facts session 6 'Environment shell' "${SHELL:-}"
  insert_row facts session 7 'Login shell' "$(printf '%s\n' "$account" | cut -d: -f7)"
  insert_row facts session 8 'Parent process' "$(ps -p "$parent_pid" -o comm=)"

  insert_row facts host 1 'Kernel release' "$(uname -r)"
  if command -v systemctl >/dev/null 2>&1; then
    insert_row facts host 2 'systemd version' "$(systemctl --version | head -n 1)"
  else
    insert_row facts host 2 'systemd version' 'systemctl is not installed'
  fi

  insert_row facts access 1 'Noninteractive sudo' "$sudo_status"
  insert_row facts access 2 'Current groups' "$groups"
  insert_row facts access 3 'Docker group ID' "$(printf '%s\n' "$docker_group" | cut -d: -f3)"
  insert_row facts access 4 'Explicit Docker group members' "$(printf '%s\n' "$docker_group" | cut -d: -f4)"

  os_release=/etc/os-release
  if [ ! -r "$os_release" ]; then
    os_release=/usr/lib/os-release
  fi
  insert_row probes os "$(cat "$os_release")"
  insert_row probes disk "$(df -P -B1 -T /)"
  insert_row probes memory "$(free -b)"

  for tool in docker go git jq ansible python3 curl ss ip ufw nft; do
    if path=$(command -v "$tool"); then
      case "$tool" in
        go) version=$(timeout 5s "$tool" version 2>&1 | head -n 2) ;;
        ss|ip) version=$(timeout 5s "$tool" -V 2>&1 | head -n 2) ;;
        *) version=$(timeout 5s "$tool" --version 2>&1 | head -n 2) ;;
      esac
      insert_row tools "$tool" "$path" "$version"
    else
      insert_row tools "$tool" '' ''
    fi
  done

  cat <<'SQL'
CREATE VIEW os_fields AS
WITH lines AS (
    SELECT unnest(string_split(output, chr(10))) AS line FROM probes WHERE name = 'os'
)
SELECT split_part(line, '=', 1) AS label,
       regexp_replace(substr(line, strpos(line, '=') + 1), '^"(.*)"$', '\1') AS value
FROM lines
WHERE regexp_matches(line, '^[A-Z][A-Z0-9_]*=');

CREATE VIEW root_disk AS
SELECT regexp_extract(
    output,
    '\n(.+?)\s+(\S+)\s+([0-9]+)\s+([0-9]+)\s+(-?[0-9]+)\s+(\S+)\s+(.+)$',
    ['source', 'kind', 'capacity', 'used', 'available', 'used_pct', 'mount']
) AS disk
FROM probes WHERE name = 'disk';

CREATE VIEW memory_rows AS
WITH lines AS (
    SELECT unnest(string_split(output, chr(10))) AS line FROM probes WHERE name = 'memory'
)
SELECT regexp_split_to_array(trim(line), '\s+') AS fields
FROM lines
WHERE regexp_matches(line, '^(Mem|Swap):');

.print 'Host fingerprint'
.print 'A snapshot of this Linux host and the account running the checks. A dash marks a missing value.'
.print ''
.print 'Session'
.print 'The environment paths come from this process. Account paths come from the passwd record.'
.print "Command: id; getent passwd UID; ps -p PPID -o comm=; HOME and SHELL variables"
SELECT label AS "Field", nullif(value, '') AS "Value"
FROM facts WHERE section = 'session' ORDER BY position;

.print ''
.print 'Operating system and kernel'
.print 'Distribution metadata comes from os-release. The kernel release comes from the running system.'
.print "Command: cat /etc/os-release (fallback /usr/lib/os-release); uname -r; systemctl --version | head -n 1"
SELECT replace(lower(label), '_', ' ') AS "Field", nullif(value, '') AS "Value"
FROM (
    SELECT 0 AS position, label, value FROM os_fields
    UNION ALL
    SELECT position, label, value FROM facts WHERE section = 'host'
) ORDER BY position, label <> 'PRETTY_NAME', label;

.print ''
.print 'Privileges and groups'
.print 'The sudo probe runs without prompting. A password requirement or sudo policy can block it.'
.print 'The Docker group row lists users explicitly named in the group record.'
.print "Command: sudo -n true; id -Gn; getent group docker"
SELECT label AS "Check", nullif(value, '') AS "Result"
FROM facts WHERE section = 'access' ORDER BY position;

.print ''
.print 'Optional tools'
.print 'Paths come from command lookup. For each installed tool, the report shows up to two lines from its version command.'
.print "Command: command -v TOOL; TOOL --version | head -n 2 (go uses version; ss and ip use -V)"
WITH version_text AS (
    SELECT name, path,
           CASE WHEN path = '' THEN 'Not installed'
                ELSE coalesce(nullif(trim(version), ''), 'No version output')
           END AS details
    FROM tools
)
-- Wrap at whitespace where possible and split a long token only when necessary.
SELECT CASE WHEN line_number = 1 THEN name ELSE '' END AS "Tool",
       CASE WHEN line_number = 1 THEN nullif(path, '') ELSE '' END AS "Path",
       rtrim(line) AS "Version output"
FROM version_text,
     unnest(regexp_extract_all(details, '(?m)\S[^\r\n]{0,51}(?:[ \t]+|$)|\S{1,52}'))
         WITH ORDINALITY AS wrapped(line, line_number)
ORDER BY name, line_number;

.print ''
.print 'Root filesystem'
.print 'Capacity, usage and space available for the filesystem containing /. Sizes use binary units.'
.print "Command: df -P -B1 -T /"
SELECT nullif(disk.source, '') AS "Filesystem", nullif(disk.kind, '') AS "Type",
       format_bytes(try_cast(disk.capacity AS BIGINT)) AS "Capacity",
       format_bytes(try_cast(disk.used AS BIGINT)) AS "Used",
       format_bytes(try_cast(disk.available AS BIGINT)) AS "Available",
       nullif(disk.used_pct, '') AS "Used %",
       nullif(disk.mount, '') AS "Mount"
FROM root_disk;

.print ''
.print 'Memory and swap'
.print 'Available estimates RAM that applications can use without swapping. Sizes use binary units.'
.print "Command: free -b"
.print 'Columns: Resource = RAM or swap. Total, Used, Free, Shared, Buffers/cache and Available are binary sizes.'
SELECT CASE fields[1] WHEN 'Mem:' THEN 'RAM' ELSE 'Swap' END AS "Resource",
       format_bytes(try_cast(fields[2] AS BIGINT)) AS "Total",
       format_bytes(try_cast(fields[3] AS BIGINT)) AS "Used",
       format_bytes(try_cast(fields[4] AS BIGINT)) AS "Free",
       format_bytes(try_cast(fields[5] AS BIGINT)) AS "Shared",
       format_bytes(try_cast(fields[6] AS BIGINT)) AS "Buffers/cache",
       format_bytes(try_cast(fields[7] AS BIGINT)) AS "Available"
FROM memory_rows ORDER BY fields[1];

.print ''
.print 'Memory occupancy'
.print 'Compare the used share within each resource. A dash means missing or undefined capacity.'
.print 'Source: used and total bytes from the same free -b sample above.'
.print 'Columns: Resource = RAM or swap. Used % = used divided by total. Share spans 0 to 100 percent.'
WITH sizes AS (
    SELECT fields[1] AS kind, try_cast(fields[2] AS BIGINT) AS capacity,
           try_cast(fields[3] AS BIGINT) AS used_bytes
    FROM memory_rows
), ratios AS (
    SELECT kind, 100.0 * used_bytes / nullif(capacity, 0) AS pct FROM sizes
)
SELECT CASE kind WHEN 'Mem:' THEN 'RAM' ELSE 'Swap' END AS "Resource",
       round(pct, 2) AS "Used %",
       CASE WHEN pct BETWEEN 0 AND 100 THEN bar(pct, 0, 100, 20) END AS "Share"
FROM ratios ORDER BY kind;
.print 'For memory pressure, also check available RAM. Occupancy alone cannot establish pressure.'
SQL
} | duckdb -batch -bail -init /dev/null -box -nullvalue '-' :memory:
