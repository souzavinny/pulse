# pulse — concurrent uptime + latency monitor API (core build)

## Summary

Build the first working version of **pulse**: an HTTP API for registering targets (HTTP
endpoints or TCP host:port), checking them concurrently on a per-target schedule, and querying
their uptime and latency. A central scheduler dispatches due checks to a bounded worker pool;
results land in a per-target in-memory ring buffer from which uptime% and latency percentiles
are computed on read. Storage sits behind an interface so a Postgres backend can drop in later
without touching the monitor or API.

## Scope

**In**
- Target CRUD: create, list, get, delete.
- Two check types: **HTTP(S)** (GET, "up" = response status matches expected; default any 2xx)
  and **TCP-connect** (host:port dial succeeds).
- Per-target interval + timeout; configurable expected status for HTTP.
- Central scheduler + fixed worker pool (bounded concurrency).
- Per-target ring buffer (last N results); stats endpoint: uptime%, last status/time, latency
  p50/p95/p99 + min/avg/max.
- Recent-results endpoint (ring buffer contents).
- Env-based config, structured logging (`log/slog`), graceful shutdown.
- Tests at every layer, all green under `go test -race` (the project gate).

**Out (deferred, not built now)**
- Auth / API keys.
- Alerting / notifications on state change.
- Postgres backend (interface only; in-memory is the sole implementation now).
- ICMP ping (HTTP + TCP only).
- HTTP methods other than GET; auth headers / custom request bodies on checks.
- Web UI / dashboard.
- External observability vendors (Sentry/OTel/PostHog) — `slog` to stdout for v1.

## Design decisions

### 1. Concurrency: central scheduler + bounded worker pool
- A single **scheduler** goroutine ticks at a configurable granularity (default 1s). On each
  tick it asks the store for targets whose `nextDue <= now` and that are **not already
  in-flight**, marks them in-flight, sets `nextDue = now + interval`, and sends a check job on a
  buffered channel.
- A fixed pool of `WORKER_COUNT` (default 10) **worker** goroutines reads jobs, runs the check,
  writes the `CheckResult` to the store, and clears the in-flight flag.
- **In-flight dedup** prevents pile-up when a check runs longer than its interval.
- *Rationale:* bounded concurrency with natural backpressure; concurrency cap is independent of
  target count. Scan-and-dispatch (vs. a `container/heap` of due times) is chosen for
  simplicity; the heap is noted as a future optimization if target counts grow large.

### 2. Graceful lifecycle via `context` + `sync.WaitGroup`
- `monitor.Service.Start(ctx)` launches scheduler + workers. Canceling `ctx` (on SIGINT/SIGTERM)
  stops the scheduler, drains/closes the job channel, and `WaitGroup`-joins the workers before
  the HTTP server shuts down with its own timeout. No leaked goroutines.

### 3. Package layout & dependency direction (inward)
```
cmd/pulse/main.go          wire config → store → monitor → http server; signals + shutdown
internal/config/config.go  env config with defaults
internal/monitor/
  types.go                 Target, CheckResult, Stats; Target validation; Store interface
  check.go                 HTTP + TCP checkers
  stats.go                 uptime% + latency percentile computation
  scheduler.go             scheduler + worker pool + Service (target mgmt, Start/Stop)
internal/store/
  memory.go                in-memory Store impl with per-target ring buffer
internal/api/
  server.go                ServeMux routes + JSON helpers
  handlers.go              thin handlers: parse → validate → call Service → encode
```
- **Domain types and the `Store` interface live in `internal/monitor`** (the consumer defines the
  interface, idiomatic Go). `internal/store` imports `monitor` to implement it; `monitor` never
  imports `store`. `api` depends on the `monitor.Service` (handlers stay thin). No import cycles;
  dependencies point inward toward `monitor`.
- *Rationale:* satisfies the project rule (logic in `internal/monitor`, storage behind an
  interface) and keeps the Postgres swap a one-package change.

### 4. Data model
- **Target:** `ID` (random hex, Postgres-portable), `Name`, `Type` (`http`|`tcp`), `Address`
  (URL for http, `host:port` for tcp), `IntervalSeconds`, `TimeoutSeconds`, `ExpectedStatus`
  (http; `0` ⇒ any 2xx), `CreatedAt`.
- **CheckResult:** `TargetID`, `Timestamp`, `Up` (bool), `Latency` (round-trip), `StatusCode`
  (http; 0 for tcp), `Error` (string, empty on success).
- **Stats (computed, not stored):** sample count, `UptimePercent`, last status + last-checked
  time, latency `p50/p95/p99/min/avg/max` (percentiles over **successful** checks; uptime over
  all checks in the window).

### 5. Storage: in-memory ring buffer behind an interface
- `Store` interface: `CreateTarget`, `GetTarget`, `ListTargets`, `DeleteTarget`, `AddResult`,
  `Results(targetID)`. Guarded by `sync.RWMutex`.
- Per-target fixed-size ring buffer of size `HISTORY_SIZE` (default 100); oldest result evicted
  on overflow. Stats are computed in `monitor` from `Results`, keeping the store a dumb
  persistence layer.

### 6. HTTP API (stdlib ServeMux, method+path patterns)
| Method & path                | Purpose                                   | Success |
|------------------------------|-------------------------------------------|---------|
| `POST /targets`              | create target (validated JSON body)       | 201     |
| `GET /targets`               | list targets (+ last status)              | 200     |
| `GET /targets/{id}`          | get one target                            | 200     |
| `DELETE /targets/{id}`       | remove target (stops checking it)         | 204     |
| `GET /targets/{id}/results`  | recent check results (`?limit` optional)  | 200     |
| `GET /targets/{id}/stats`    | computed uptime + latency stats           | 200     |
| `GET /healthz`               | service liveness                          | 200     |

- **Validation at the boundary:** `type` ∈ {http,tcp}; http `Address` must parse as a URL with
  scheme; tcp `Address` must be valid `host:port`; `IntervalSeconds`/`TimeoutSeconds` > 0.
  Failures → `400` with a JSON error. Unknown id → `404`. JSON encode/decode via small helpers.

### 7. Config (env, with defaults)
`PORT` (8080), `WORKER_COUNT` (10), `HISTORY_SIZE` (100), `SCHEDULER_TICK` (1s),
`DEFAULT_INTERVAL` (30s), `DEFAULT_TIMEOUT` (5s). Loaded once into a `config.Config` struct.

## Task breakdown (execution order; each independently testable)

1. **Config + domain types + in-memory store.**
   - `config.Config` from env with defaults; `Target`/`CheckResult`/`Stats`; `Target.Validate()`;
     `Store` interface; `internal/store` ring-buffer impl.
   - *Verify:* unit tests — config defaults + overrides; store CRUD; ring-buffer eviction at
     `N+1`; concurrent `AddResult`/`Results` under `-race`; `Validate` rejects bad input.

2. **Checkers (HTTP + TCP).**
   - `check.go`: HTTP GET with timeout (up = expected/2xx, capture status + latency); TCP dial
     with timeout (up = connect succeeds, capture latency); both return a `CheckResult`.
   - *Verify:* `httptest.Server` cases — 2xx up, non-matching status down, timeout, connection
     refused; TCP — `net.Listen` reachable port up, closed port down. Assert latency populated.

3. **Stats computation.**
   - `stats.go`: uptime% over window, latency percentiles/min/avg/max over successful checks.
   - *Verify:* deterministic result sets → expected numbers; empty-window and all-down edge cases.

4. **Scheduler + worker pool + Service.**
   - `scheduler.go`: tick→find-due→dispatch with in-flight dedup; worker loop; `Service` wrapping
     the store with target management + `Start(ctx)`/`Stop`.
   - *Verify:* with a fast tick + short interval and an injected checker, results accumulate for a
     target; a long-running check is not double-dispatched (dedup); `Stop` drains workers with no
     leaks; runs clean under `-race`. (Tick is configurable + checker injectable to keep
     time-based tests deterministic — see Risks.)

5. **HTTP API.**
   - `server.go`/`handlers.go`: ServeMux routes, JSON helpers, validation, status codes.
   - *Verify:* `httptest` handler tests for each endpoint — create→get→list→delete happy path,
     400 on invalid body, 404 on unknown id, results/stats shape.

6. **Wiring + graceful shutdown + README.**
   - `cmd/pulse/main.go`: load config → build store → `Service.Start` → `http.Server`; SIGINT/
     SIGTERM → cancel context → drain workers → server shutdown with timeout. `log/slog` setup.
   - *Verify:* `go build ./...`; a minimal integration test exercising the wired mux
     (create a target pointing at an `httptest.Server`, poll `/stats` until a result lands);
     manual smoke via `curl` documented in README. Full gate green: `gofmt`, `go vet`,
     `go build`, `go test -race`.

## Risks & mitigations
- **Flaky time-based scheduler tests.** Mitigation: configurable scheduler tick, injectable
  checker (fake), and poll-with-deadline assertions instead of fixed sleeps; everything under
  `-race`.
- **TCP-check semantics.** "Up" = successful dial within timeout only (no payload exchange).
  Documented as such; revisit if a read/banner check is wanted later.
- **Ring-buffer window vs. long outages.** Uptime% reflects only the last N checks, not
  all-time. Acceptable for v1 (bounded memory); a Postgres backend can answer historical queries
  later. Called out in README.
- **Goroutine leaks on shutdown.** Mitigated by context cancellation + `WaitGroup` join; verified
  by the scheduler `Stop` test under `-race`.

## Open questions
- Default expected-status semantics: confirm "any 2xx" as the default (vs. requiring an explicit
  code). Plan assumes 2xx-class.
- `DELETE` on a target with in-flight checks: plan lets the in-flight check finish, then the
  target is gone (its results are dropped with it). Confirm that's acceptable vs. retaining
  orphaned results.

## Rollback
Greenfield, no migrations, no external state. Rollback = revert the commits. Each task is a
self-contained, independently testable increment, so partial progress is safe to land or drop.
