# bu-cloud

A Go CLI for Browser Use Cloud API v4. Build with Go 1.26 or newer:

```sh
go build ./cmd/bu-cloud
# Or install on your Go binary path:
go install github.com/nickstrad/lab-tools/bu-cloud/cmd/bu-cloud@latest
```

Set `BROWSER_USE_API_KEY` in the environment. There is no key flag. On lab
machines the key lives in Infisical (`prod:/shared`). Use
`lab-secrets run -- bu-cloud browsers list` (see
[../secrets/README.md](../secrets/README.md)) instead of a local `.env`
file. The tool
never includes upstream bodies, transport errors, or the key in diagnostics.
`BROWSER_USE_API_BASE` defaults to `https://api.browser-use.com/api/v4`.
An override replaces that entire base, including the version path; it must
use HTTPS, with no userinfo, query or fragment. HTTP is allowed for loopback
hosts (`localhost`, `127.0.0.1`, `::1`) for local tests. An override receives
your key, so use only a server you trust. Redirects are rejected.

```sh
bu-cloud run --task 'Return the title of https://example.com' --model bu-ultrafast --timeout 2m
bu-cloud browsers list
bu-cloud browser start --timeout-minutes 10
bu-cloud browser stop 00000000-0000-0000-0000-000000000000
```

Put flags before positional arguments. Data output is always JSON, one
value per command. Errors and help go to stderr. Exit codes follow
`pplx-search`: 0 for success/help, 2 for flag/command syntax errors, 1 for
validation, provider, cleanup or output errors. Failed and cancelled runs
print their terminal JSON and exit 1. A valid terminal result is also printed
when billing cleanup fails; stderr reports cleanup failure and the exit code
is 1, even if the JSON status is `completed`. Consumers must check the exit
code as well as status. Errors before a valid terminal result produce no
result JSON. Run output contains `id`, `sessionId`,
`status`, `model` and nullable `result`; browser output contains `id`,
`status`, nullable `cdpUrl` and nullable `agentSessionId`. List emits an array
across all pages, including stopped browsers and `[]` for no browsers.
Treat CDP connection URLs as credentials.

## Lifetimes and billing

`run` starts a new session, polls `/runs/{id}/status` every two seconds, and
fetches `/runs/{id}` once terminal. The default model is `bu-ultrafast`;
`bu-fast` is also supported. Its local deadline defaults to five minutes
(range 1 second–1 hour). SIGINT and SIGTERM trigger cleanup.

Known terminal runs skip cancellation and list browsers filtered by the new
`agentSessionId`, stopping each active browser with `PATCH /browsers/{id}`
and `{"action":"stop"}`. Nonterminal or unknown runs first attempt
`POST /runs/{id}/cancel`; its response must confirm a terminal state.
A failed cancellation remains a cleanup error, even if a subsequent status
check finds the run terminal, and does not prevent browser cleanup.

After cancellation, cleanup rechecks the owned browser list until there are
two consecutive observations with no active browsers, separated by a
two-second grace period (the injected poll interval in tests). Active
browsers, including late arrivals, are stopped and reset that count. If the
cancel response did not confirm terminal state, cleanup also rechecks run
status. Settling requires terminal confirmation. All cleanup uses a fresh
60-second context, including after cancellation or polling failure; request
time counts toward this bound. List/stop/ownership failures, unconfirmed
cancellation, or expiration produce exit 1 with resource IDs to inspect.
Only validated browsers belonging to the newly owned session are stopped.

These bounded observations reduce the provisioning race; they cannot prevent
arbitrarily delayed browser provisioning after the settling window. Inspect
the reported run/session/browser IDs after any cleanup failure. SIGINT and
SIGTERM remain captured during cleanup, so a second Ctrl-C does not force
exit; hard process termination can interrupt cleanup.

V4 keeps agent browsers alive for at least 120 seconds after a run, which
is billed. We explicitly send `keepAlive: 120` and stop them during cleanup.
The request also sends the documented default `maxCostUsd: "25"` model/search
budget; this excludes browser time and is not a total cost guarantee.

**V4 does not support `maxSteps` or a run timeout field.** `--max-steps` is
rejected rather than sending an invented limit. Use `--timeout` to bound
local execution. There is no server deadline to set for an agent run; hard
process termination or a network outage can prevent cleanup. Creation
requests are never retried: a lost response may mean creation succeeded
without returning IDs. If that happens, inspect `browsers list` and the
vendor dashboard before retrying. The CLI reports this uncertainty.

`browser start` returns an active browser's ID and CDP connection URL for
Playwright/Puppeteer. Its server timeout defaults to 10 minutes (1–240).
**You own stopping it once JSON is printed.** Closing a CDP client does not
end billing. Stop it explicitly; the server timeout is a backstop. If start
returns a malformed response with a usable ID, or output fails, the tool
attempts to stop that browser. Unused reserved time is refunded by the
provider when stopped, subject to its billing rules.

Every HTTP request has a 30-second deadline; parent and cleanup deadlines
may shorten it. Responses are bounded to 8 MiB. UUIDs, known statuses,
connection URLs, pagination and resource ownership are validated. Provider
errors never include raw response bodies. Automatic retries are omitted to
keep creation unambiguous and request counts bounded.

## Development

```sh
env -u BROWSER_USE_API_KEY go test ./...
env -u BROWSER_USE_API_KEY go test -race ./...
go vet ./...
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o /tmp/bu-cloud-linux ./cmd/bu-cloud
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o /tmp/bu-cloud-macos ./cmd/bu-cloud
```

The standard library is the only dependency. Tests cover each layer,
fake HTTP servers, cleanup paths and a built executable. `TestLiveList`
runs a read-only list request only when `BROWSER_USE_API_KEY` is present.
Use `lab-secrets run -- go test -run TestLiveList ./...` to supply it. The
test never creates resources. Live run smoke is separate and incurs charges.
No live validation was performed during implementation.

The structure follows `pplx-search`: pure `internal/domain`, a provider
adapter in `internal/browseruse`, the client interface and use cases in
`internal/cloud`, `internal/cli`, and executable wiring in `cmd/bu-cloud`.
The output structs are JSON DTOs with explicit validation; the task is an
immutable constructed value. Deliberate differences are JSON-only output,
environment-only auth, a configurable API base, no HTTP frontend, no
creation retries, lifecycle cleanup and the read-only key-gated live test.
See [the Go approach](../GO-CODING-APPROACH.md).

API contract checked on 2026-12-01 against the official
[vibecoding guide](https://docs.browser-use.com/cloud/vibecoding) and
[v4 OpenAPI](https://docs.browser-use.com/cloud/openapi/v4.json), especially
`RunCreateRequest`, `RunStatusResponse`, `RunSummary`, browser schemas and
`POST /runs/{run_id}/cancel`. The Cloud API differs from the open-source
Python library. Recheck those sources before adding fields or endpoints.
