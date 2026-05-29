# pulse — core implementation report

Implements `plans/pulse-core-plan.md` in full (Tasks 1–6), plus the fixes from
`reports/pulse-core-review.md` (see `reports/pulse-core-review-fixes.md`). Branch:
`feat/pulse-core-monitor`. Full gate green throughout (`gofmt`, `go vet`, `go build`,
`go test -race`).

## What was built, task by task

### Task 1 — config, domain types, in-memory store (`3b51551`)
- `internal/config`: env config with validated defaults.
- `internal/monitor/types.go`: `Target`, `CheckResult`, `Stats`, `Target.Validate`, and the
  `Store` interface (defined in the consumer package).
- `internal/store`: in-memory `Store` with a per-target ring buffer.
- **Validation:** config defaults/overrides/invalid; store CRUD, ring eviction, concurrent access
  under `-race`; `Validate` table.

### Task 2 — HTTP + TCP checkers (`db31f36`)
- `Checker` probes HTTP (up = expected status, default any 2xx) and TCP-connect, with per-check
  deadlines from the context.
- **Validation:** `httptest` status/refused/timeout cases; TCP reachable/closed.

### Task 3 — stats (`ed1f7e5`)
- `ComputeStats`: uptime% over all results; latency min/avg/p50/p95/p99/max over successful checks
  (nearest-rank).
- **Validation:** mixed/empty/all-down/single-sample cases with hand-computed expectations.

### Task 4 — scheduler + worker pool + Service (`9cb172e`)
- One scheduler scans for due targets each tick and dispatches to a bounded worker pool;
  in-flight dedup; graceful `Start`/`Stop`; injectable clock for deterministic tests.
- **Validation:** dispatch/reschedule, in-flight dedup, clean stop, validation→`ErrInvalid`, stats.

### Review fixes (`9f96407`)
All findings from the reviewer swarm, each with a confirming test and an adversarial
verification pass. Details in `reports/pulse-core-review-fixes.md`. Headlines: SSRF guard,
input bounds, target cap, error sanitization, silent-error logging, hot-path/locking perf,
graceful-shutdown drain + a `WaitGroup` race the verification caught.

### Task 5 — HTTP API (`95eda86`)
- `internal/api`: ServeMux routes (target CRUD, results, stats, healthz); thin handlers over a
  consumer-defined `Service` interface; error mapping (400/404/429); size-capped bodies that
  reject unknown fields; **ms-based response DTOs** (resolves review N2); newest-first results
  with `?limit`; list sorted by creation time at the API layer (per review S7).
- **Validation:** create defaults + errors, list/get/delete, results ordering + limit + bad-limit,
  stats shape, 404s, healthz — all via `httptest` against the real `Service` + store.

### Task 6 — wiring, graceful shutdown, README (`f54945a`)
- `cmd/pulse/main.go`: config → store → checker → `Service` → `http.Server`; `signal.NotifyContext`
  shutdown that drains checks then shuts the server with a timeout; `slog` to stdout. Wires the
  previously-inert `ALLOW_INTERNAL_TARGETS` / `MAX_TARGETS` / `WORKER_COUNT`.
- End-to-end integration test (scheduler probes a real upstream → result via `/stats`).
- README with API + config reference and design caveats.
- **Validation:** `go build ./...`; integration test; manual binary smoke (monitored its own
  `/healthz`, `last_up:true`; graceful shutdown on SIGTERM).

## Key decisions / deviations from the plan

- **Injectable clock (`Options.Now`)** — added beyond the plan's "configurable tick + injectable
  checker" to keep scheduler tests deterministic without real-time sleeps. Production leaves it nil.
- **`ListTargets` returns insertion order, not sorted** — moved display sorting to the API layer
  (review S7); the store no longer sorts on the scheduler's hot path.
- **SSRF blocked by default** — `ALLOW_INTERNAL_TARGETS=false`. New config surface
  (`MAX_TARGETS`, ceilings) added during the review-fix pass.
- **ms DTOs in the API** — domain keeps `time.Duration`; the API converts to milliseconds, so the
  JSON contract is friendly and the domain stays pure (this is the N2 resolution).
- **`config` imports `monitor`** — to validate `DEFAULT_INTERVAL`/`DEFAULT_TIMEOUT` against the
  shared bounds (dependency points inward; acyclic).

## Open items / follow-ups

- **N2 is now resolved** by the API DTOs; no remaining deferral.
- **CGNAT `100.64.0.0/10`** is not in the SSRF blocklist (stdlib `IsPrivate` excludes it). File if
  shared-address-space SSRF defense-in-depth is wanted.
- **`MAX_TARGETS` has no upper ceiling** — it doesn't pre-allocate, so a large value is the
  operator's deliberate choice; add a ceiling if desired.
- **Postgres store** — the `Store` interface is the seam; a SQL backend can answer historical
  (beyond-window) queries the in-memory ring can't.
- **Deferred-by-scope from the plan:** auth, alerting on state change, request access logging,
  CORS — all out of scope for this core build.

## How to run

```sh
go build -o pulse ./cmd/pulse && ./pulse        # :8080
./.claude/gate.sh                                # full gate
```
