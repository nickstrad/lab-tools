# Linux lab tool index

Each command is linked to the lesson where it was introduced. Example values are illustrative, not host measurements.

| Tool | First lesson | Purpose |
| --- | --- | --- |
| [Bash](#bash), [uname](#uname), [getconf](#getconf), [awk](#awk), [procfs](#procfs) | [Host inventory](../lessons/00-orientation/01-host-inventory/lesson.md) | Read the kernel and process view |
| [du](#du), [df](#df) | [Orientation optional](../lessons/00-orientation/01-host-inventory/optional.md) | Allocation and filesystem capacity |
| [git rev-parse](#git-rev-parse), [git grep](#git-grep) | [Map one request](../lessons/01-introduction/01-map-one-request/lesson.md) | Inspect committed source |
| [time](#time), [timeout](#timeout), [head](#head), [sha256sum](#sha256sum), [sleep](#sleep), [/dev/zero](#dev-zero) | [Elapsed versus CPU](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md) | Controlled timing and input |
| [mktemp](#mktemp), [cat](#cat), [rm](#rm) | [Timing optional](../lessons/01-introduction/02-elapsed-vs-cpu/optional.md) | Private evidence file |
| [vmstat](#vmstat), [/dev/null](#dev-null) | [Host baseline](../lessons/01-introduction/03-host-baseline/lesson.md) | Sample system activity; discard unneeded output |
| [Request fixture](#request-fixture) | [Test a hypothesis](../lessons/02-methodologies/01-test-a-hypothesis/lesson.md) | Shared stage-timing experiment with configurable synthetic delays |
| [Go CLI](#go-cli), [Go time package](#go-time-package) | [USE method](../lessons/02-methodologies/02-use-method/lesson.md) | Compile bounded local fixtures and measure elapsed durations |
| [Go concurrency](#go-concurrency), [Go fixture runner](#go-fixture-runner) | [Concurrency sweep](../lessons/02-methodologies/03-concurrency-sweep/lesson.md) | Bounded concurrent clients, lease limit and shared local Go execution |

## Bash

Runs scripts, connects commands with pipes and handles variables. `bash run.sh` runs a script in the current directory. `set -e` exits on unhandled failure, `-u` errors on unset variables, and `-o pipefail` makes pipeline failures visible. `read -r -p 'Path: ' repo` reads a path without treating backslashes as escapes. `bash -c 'sleep "$1"' _ 2` passes 2 as the first positional argument; underscore fills $0. Quote variables to preserve spaces. `printf '%s\n' hello` prints a string and newline.

In [Host baseline](../lessons/01-introduction/03-host-baseline/lesson.md), `vmstat -y -w 1 15 &` starts the finite sampler in the background; `$!` is its PID, and `wait "$monitor"` waits for that specific child to finish and returns its exit status. `command -v vmstat` checks that Bash can resolve the command; the experiment exits before launching work if a required tool is missing. `[[ -r /proc/stat ]]` tests readability. The timed command is separate from the sampler.

In [Operation timing](../lessons/01-introduction/04-operation-timing/lesson.md), `bash -c 'exit 7'` returns a deliberate failure; `command || status=$?` captures the nonzero exit code immediately. `case "$status" in 0) ...;; 124) ...;; *) ...;; esac` selects an outcome. A function groups each attempt, `local` scopes variables, `shift 2` removes its first two arguments, and `"$@"` forwards the remaining arguments without splitting them. `$((started + 1))` adds one to a count. `{ time COMMAND; } 2>&1` combines timing and command output. Expected nonzero exits are handled without terminating the whole experiment under `set -e`. The script checks that all four attempts reach a terminal observation and that each exit status matches its fixture.

In [Counters, profiles and traces](../lessons/01-introduction/05-counters-profiles-traces/lesson.md), `time { sleep "$2"; head -c 8388608 /dev/zero | sha256sum; }` times a group of sequential operations as one stage. Braces group commands in the current shell; semicolons separate them, including before the closing brace. `bash -euo pipefail -c '...' _ "$lease_delay" "$backend_delay"` passes two stage delays to a child shell. The started and success counters increment explicitly; success is printed only after both phases complete. Each case has independent counters.

In [Repeat the baseline](../lessons/01-introduction/06-repeat-the-baseline/lesson.md), `script=${BASH_SOURCE[0]}` identifies the current script's invocation path. `${script%/*}` removes its last slash-separated component; the case pattern `*/*` checks whether a directory is present, otherwise the directory is `.`. This lets the wrapper find an earlier script relative to its own location without depending on the caller's working directory (ordinary checkout, not a symlink to the script elsewhere). `for trial in 1 2 3; do ...; done` repeats the existing script exactly three times. `if ! bash "$baseline" 2>&1; then ...; fi` stops on a failed trial, merging stderr into stdout for readability. Example: `bash systems-performance/lessons/01-introduction/06-repeat-the-baseline/run.sh` from the repo root prints three labeled pairs.

In [Test a hypothesis](../lessons/02-methodologies/01-test-a-hypothesis/lesson.md), `source "$here/../../../shared/request-fixture.sh"` loads Bash function definitions into the current shell. Unlike launching `bash script.sh`, sourcing makes those functions available to the caller; source only trusted checked-in code. `local TIMEFORMAT='request_elapsed_s=%3R'` scopes the timing format to the helper function. Both runners set strict error handling before sourcing. The helper does no work at load time; `request_fixture_check` validates prerequisites and `request_fixture_run` performs one bounded request.

In [USE method](../lessons/02-methodologies/02-use-method/lesson.md), the runner uses local/offline Go environment settings to keep its child Go command limited. The [shared Go fixture runner](#go-fixture-runner), extracted in Concurrency sweep, now applies these settings as command-scoped environment assignments, not to your login shell. See [Go CLI](#go-cli).

## uname

`uname -sr` prints the running kernel name (-s) and release (-r), not Ubuntu release. E.g. Linux 6.x identifies the kernel family. Ubuntu userspace release is separate in /etc/os-release. [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md).

## getconf

`getconf _NPROCESSORS_ONLN` prints the number of online logical CPUs visible to the OS. Example 12 does not mean a container has 12 CPUs of quota. [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md).

## awk

`awk '/^Cpus_allowed_list:/ {print $2}' /proc/self/status` matches a named line and prints its second whitespace-delimited field. Example 0-3 means CPUs 0 through 3 are allowed. Dividing meminfo KiB by 1024 converts to MiB. [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md).

## procfs

The /proc virtual filesystem exposes kernel state, not ordinary files. /proc/self/status describes the reader; /proc/meminfo exposes host-visible memory. `awk '/^MemAvailable:/ {print}' /proc/meminfo` shows estimated available memory (kB here means 1024 bytes). [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md); [kernel docs](https://docs.kernel.org/filesystems/proc.html).

## du

`du -sh -- .` totals allocated blocks in the directory tree: -s one summary, -h human units, -- ends options. Example 24K is about 24 KiB allocated. `--apparent-size` instead totals logical sizes; sparse files can differ. Run only on a small scoped tree. [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md).

## df

`df -h -- .` reports capacity for the filesystem containing the current directory. Avail is space available to unprivileged users; it is not the directory's size. [First lesson](../lessons/00-orientation/01-host-inventory/lesson.md).

## git rev-parse

`git rev-parse --show-toplevel` identifies the checkout root; `git rev-parse --verify HEAD` resolves the current commit. `git -C "$repo"` runs Git at the chosen path. A commit SHA does not include uncommitted edits. [First lesson](../lessons/01-introduction/01-map-one-request/lesson.md).

## git grep

From mini-gateway, `git grep -n -e ActDBWrite HEAD -- internal/shell/engine.go` prints source matches at HEAD. -n line number, -e pattern, -E extended regex, -m 3 limit per file, -- ends revision/options before paths. No match is not proof of absence elsewhere. [First lesson](../lessons/01-introduction/01-map-one-request/lesson.md).

## time

`time sleep 1` in Bash reports real (elapsed), user and sys CPU seconds. GNU /usr/bin/time -f formats %e elapsed, %U user, %S system, %x exit. Bash TIMEFORMAT uses %3R, %3U, %3S. Summed CPU time can exceed elapsed on multiple cores. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

[Operation timing](../lessons/01-introduction/04-operation-timing/lesson.md) uses Bash's `time` around each `timeout` invocation, with `TIMEFORMAT='elapsed_s=%3R user_s=%3U system_s=%3S'`. This measures the local wrapper/child lifecycle, including startup and teardown. Compare elapsed seconds across outcome classes; do not interpret CPU time as network latency or divide by an average duration to infer concurrent throughput.

In [Counters, profiles and traces](../lessons/01-introduction/05-counters-profiles-traces/lesson.md), changing `TIMEFORMAT="span=lease_wait elapsed_s=%3R"` labels a timed phase. A separate outer `time` measures the wrapper's full request lifecycle. Example: lease 0.601 seconds, backend 0.016 seconds, whole request 0.620 seconds. Nested timing scopes differ; the sum of serial phases can omit startup and logging overhead. This labeled timing log is not a sampled stack profile or a complete distributed trace.

In [Repeat the baseline](../lessons/01-introduction/06-repeat-the-baseline/lesson.md), the existing lesson 2 timer is called three times per condition. Compare medians and the observed minimum–maximum range within each condition; `0.01, 0.02, 0.01` seconds have median 0.01 and range 0.01–0.02. GNU time's decimal precision and Bash's millisecond display can hide smaller differences. Check matching input and successful exit before comparing. Three observations do not establish statistical significance.

## timeout

`timeout 1s sleep 2` sends a termination signal at the deadline; GNU timeout normally exits 124 when its deadline expires. It is not a guarantee of immediate termination for all processes. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

In [Host baseline](../lessons/01-introduction/03-host-baseline/lesson.md), `timeout -k 2s 20s COMMAND` requests termination at 20 seconds and sends SIGKILL two seconds later if the managed command has not stopped. Only the disposable checksum workload is managed. A timeout or nonzero exit invalidates the comparison.

In [Operation timing](../lessons/01-introduction/04-operation-timing/lesson.md), `timeout -k 1s 2s sleep 4` normally returns 124 after about two seconds. Zero means the managed command succeeded; 124 normally indicates a deadline (a command can also independently return 124); other nonzero codes indicate a command failure or wrapper error. A forced kill may return 137, which alone does not establish the cause. The controlled fixture uses 7 for deliberate rejection and reserves 124 for deadline. The one-second grace is not an extra success budget. For real services record explicit outcomes rather than assuming process status alone proves cancellation.

In [USE method](../lessons/02-methodologies/02-use-method/lesson.md), `timeout -k 2s 90s go run -p=2 main.go` bounds the entire compile-and-run lifecycle (when run in the lesson directory with the runner's environment). The three-second fixture's own window excludes compilation. Nonzero wrapper status means the comparison is invalid; simulated admission rejections are counted separately inside the fixture.

## head

`head -c 8 /dev/zero | wc -c` prints 8: -c selects bytes; wc -c counts bytes. The lesson uses 8388608 bytes (8 MiB). [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## sha256sum

`printf abc | sha256sum` hashes the input; the digest starts ba7816bf. A trailing dash denotes standard input. Matching digests verify identical input for this experiment, not identical elapsed time. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## sleep

`sleep 2` waits two seconds, normally using very little CPU; scheduling can extend elapsed time. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## Dev zero

/dev/zero supplies zero-valued bytes on read. `head -c 1 /dev/zero | sha256sum` hashes one binary zero, not the ASCII digit. Bound reads to avoid unlimited streams. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## mktemp

`mktemp "${TMPDIR:-/tmp}/elapsed-vs-cpu.XXXXXX"` creates a new private file and prints its path. The Xs become a unique suffix. Redirect with >"$timing_file" 2>&1 to capture stdout and stderr. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## cat

`cat "$timing_file"` writes the named file to the terminal. Use on small known files only. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## rm

`rm -- "$timing_file"` removes only the exact owned temporary file created in the optional exercise. -- ends options. Do not reuse this with an unknown path. [First lesson](../lessons/01-introduction/02-elapsed-vs-cpu/lesson.md).

## git pull

`git pull --ff-only` fetches upstream changes and updates a branch only if it can fast-forward. Run on main from lab-tools. Divergence fails rather than silently merging. [Course README](../README.md).

## vmstat

The procps vmstat utility summarizes Linux task, memory, swap, I/O and CPU activity. Try `vmstat -y -w 1 3` for three one-second samples. `-y` omits the since-boot first report, `-w` uses wider columns, 1 is seconds between samples and 3 is the sample count. `r` counts runnable tasks, `b` counts tasks blocked for I/O, and both are instantaneous observations; `us`, `sy`, `id`, `wa`, `st` describe CPU-time percentages over the interval. `cs` and `in` are context-switch and interrupt rates per second. For example, `id=99` means roughly 99% of visible system CPU time was idle in that interval. It is not a statement about a specific pod or core. `si/so` describe swap traffic and `bi/bo` describe block-device traffic. A short sample or rounded percentage can miss bursts. Compare across windows, not isolated peaks. [First lesson](../lessons/01-introduction/03-host-baseline/lesson.md); [manual](https://man7.org/linux/man-pages/man8/vmstat.8.html).

## Dev null

/dev/null is a device that discards bytes written to it. `printf '%s\\n' hello >/dev/null` completes without printing hello to your terminal or storing it in a regular file. Bash's `>` redirects stdout (not stderr); the checksum phase discards digests to keep vmstat readable while retaining errors and command exit status. Do not confuse it with /dev/zero, which supplies zero bytes on reads. [First lesson](../lessons/01-introduction/03-host-baseline/lesson.md).

## Request fixture

The [shared Bash helper](../shared/request-fixture.sh) was extracted from [Counters, profiles and traces](../lessons/01-introduction/05-counters-profiles-traces/lesson.md) when reused in [Test a hypothesis](../lessons/02-methodologies/01-test-a-hypothesis/lesson.md). From the course root, run `bash -euo pipefail -c 'source shared/request-fixture.sh; request_fixture_check; request_fixture_run example 0.6 0.2'`. The three positional arguments are case label, lease delay in seconds, backend delay in seconds. Use small nonnegative delays within the fixed eight-second request deadline. The helper checks prerequisites, then each request emits started/success counters, named stage durations in seconds, one digest and whole-request elapsed time. Example: lease 0.602, backend 0.225, whole request 0.832, success 1. This is simulated waiting plus an 8 MiB checksum, not a live database or distributed trace. The original lesson 5 runner remains compatible; the new lesson uses A/B/A to vary only lease delay. Failed cases stop the wrapper; check matching digests before interpretation.

## Go CLI

The Go command compiles and runs Go programs. `go run -p=2 main.go` compiles the named file and executes it, with at most two concurrent build tasks. Use the [lesson runner](../lessons/02-methodologies/02-use-method/lesson.md) from the repository root: it checks command availability and sets `GOTOOLCHAIN=local` (no automatic toolchain download), `GO111MODULE=off` (standalone standard-library fixture), `GOPROXY=off GOSUMDB=off` (no dependency or checksum service lookup), `GOWORK=off` (ignore workspace), `GOFLAGS=''` (no inherited build flags), and `GOMAXPROCS=2` (at most two logical processors executing Go code simultaneously per process, not a strict OS CPU quota). The first run may populate Go's normal build cache and take longer; subsequent runs may reuse cached builds. Expect a header and two USE trial rows or three concurrency-sweep rows, not a saved executable. An exit failure means the fixture failed, not an application rejection. [Go command documentation](https://pkg.go.dev/cmd/go). [First lesson](../lessons/02-methodologies/02-use-method/lesson.md).

## Go time package

Go's standard library `time.Now()` records a time value; `time.Since(start)` and `end.Sub(start)` use its monotonic component when available, making elapsed intervals robust to wall-clock adjustments. `time.Sleep(150 * time.Millisecond)` pauses the goroutine for at least about 150 ms; scheduling can extend it. `float64(d) / float64(time.Millisecond)` converts a duration to milliseconds without truncating whole milliseconds. The [USE fixture](../lessons/02-methodologies/02-use-method/main.go) measures actual lease hold and observation intervals, and derives the utilization percentage. Example: 300.8 ms busy / 1502.0 ms window × 100 = 20.0%. These are elapsed resource-occupancy measurements, not CPU time. [Package documentation](https://pkg.go.dev/time). [First lesson](../lessons/02-methodologies/02-use-method/lesson.md).

## Go concurrency

[Concurrency sweep](../lessons/02-methodologies/03-concurrency-sweep/lesson.md) uses `go func(id int) { ... }(client)` to launch a goroutine per client. Each worker completes one request before sending its next (closed loop). `make(chan struct{}, 2)` creates a buffered channel that can hold two empty tokens. Sending `leases <- struct{}{}` blocks if both tokens are present; `<-leases` removes a token, freeing a slot. A separate start channel is closed once to release waiting workers. `sync.WaitGroup` uses Add(1) before launching each worker, Done on its exit, and Wait before reading its samples. Distinct sample indices avoid concurrent writes to the same element. This semaphore models two in-flight backend leases, not two CPU cores, and does not establish FIFO fairness or implement production cancellation. See [source](../lessons/02-methodologies/03-concurrency-sweep/main.go), [Go channels](https://go.dev/ref/spec#Channel_types) and [sync.WaitGroup](https://pkg.go.dev/sync#WaitGroup).

## Go fixture runner

The [shared Bash helper](../shared/run-go-fixture.sh) replaces identical local Go launch logic in USE method and Concurrency sweep. From the course root, run `bash -euo pipefail -c 'source shared/run-go-fixture.sh; run_go_fixture lessons/02-methodologies/03-concurrency-sweep/main.go'`. Source only trusted checked-in code; the helper does not execute until called. It checks Go and timeout availability; the existing [Go CLI](#go-cli) local/offline flags and [timeout](#timeout) bound compilation and execution of the chosen file. Its environment assignments apply only to the managed command and descendants. The existing per-lesson run.sh entry points remain valid, including when invoked from their own directories. Successful output is the fixture's own trial summary; a nonzero exit invalidates that run. Go's ordinary cache may be populated; do not delete it as cleanup. [First extraction](../lessons/02-methodologies/03-concurrency-sweep/lesson.md).
