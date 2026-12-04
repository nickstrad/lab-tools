#!/bin/sh
# Show the layers under an application: userspace, kernel and execution
# environment. Read-only. See ../duckdb-style.md.
if ! command -v duckdb >/dev/null 2>&1; then
  printf 'os-layers: duckdb CLI is required\n' >&2
  exit 1
fi

export LC_ALL=C

os_release=/etc/os-release
[ -r "$os_release" ] || os_release=/usr/lib/os-release
# Source in a subshell so the file's variables do not leak into this script.
distro=$(. "$os_release" && printf '%s' "$PRETTY_NAME")
version_id=$(. "$os_release" && printf '%s' "$VERSION_ID")

# systemd-detect-virt prints "none" and exits 1 when it detects nothing, so
# judge the result by its output rather than its exit status.
if command -v systemd-detect-virt >/dev/null 2>&1; then
  virt=$(systemd-detect-virt 2>/dev/null)
  virt=${virt:-'detection failed'}
else
  virt='systemd-detect-virt is not installed'
fi

# Quote a value as a SQL string literal.
quote() {
  printf "'%s'" "$(printf '%s' "$1" | sed "s/'/''/g")"
}

{
  printf 'CREATE TABLE facts (layer VARCHAR, position INTEGER, field VARCHAR, value VARCHAR);\n'
  row() {
    printf 'INSERT INTO facts VALUES (%s, %s, %s, %s);\n' \
      "$(quote "$1")" "$2" "$(quote "$3")" "$(quote "$4")"
  }
  row userspace 1 'Distribution' "$distro"
  row userspace 2 'VERSION_ID' "$version_id"
  row kernel 1 'Release' "$(uname -r)"
  row environment 1 'Architecture' "$(uname -m)"
  row environment 2 'Virtualization' "$virt"

  cat <<'SQL'
.print 'OS layers'
.print 'An application sits on userspace, which sits on a kernel, which runs in an'
.print 'execution environment. Each section below looks at one layer, top down.'

.print ''
.print '1. Userspace'
.print 'The distribution supplies the packages, libraries and tools that applications'
.print 'use, and sets how long they receive updates. VERSION_ID names its release.'
SQL
  # The path varies by host, so this line sits outside the quoted heredoc.
  printf '.print "Command: . %s && echo $PRETTY_NAME && echo $VERSION_ID"\n' "$os_release"

  cat <<'SQL'
SELECT field AS "Field", nullif(value, '') AS "Value"
FROM facts WHERE layer = 'userspace' ORDER BY position;

.print ''
.print '2. Kernel'
.print 'The kernel handles scheduling, memory, networking and filesystems. Programs'
.print 'reach it through system calls. Its release number is versioned separately'
.print 'from the distribution VERSION_ID above.'
.print 'Command: uname -r'
SELECT field AS "Field", nullif(value, '') AS "Value"
FROM facts WHERE layer = 'kernel' ORDER BY position;

.print ''
.print '3. Execution environment'
.print 'The processor architecture determines which binaries can run. Virtualization'
.print 'names a detected VM or container. "none" means nothing was detected, which'
.print 'does not prove the host is bare metal.'
.print 'Command: uname -m; systemd-detect-virt'
SELECT field AS "Field", nullif(value, '') AS "Value"
FROM facts WHERE layer = 'environment' ORDER BY position;
SQL
} | duckdb -batch -bail -init /dev/null -box -nullvalue '-' :memory:
