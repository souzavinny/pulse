# pulse — review: `feat/pulse-core-monitor` (Tasks 1–4)

**Scope:** branch diff vs `master` (merge-base `e3db0fa`). Covers config, domain types,
in-memory store, HTTP+TCP checkers, stats, and the scheduler + worker pool + Service.
**The HTTP API (Task 5) and auth are not implemented yet** — items deferred by the plan are
noted but not counted against the diff.

**Reviewers:** code (correctness/conventions), security, architecture, performance.

All committed code is `gofmt`-clean, `go vet`-clean, and green under `go test -race`.

---

## Blocking

### B1. SSRF — checkers reach any address with no network-scope restriction
`internal/monitor/check.go:21-26,38-78` — *security*

The HTTP checker (`http.Client{}`, follows redirects by default) and the TCP dialer accept
arbitrary user-supplied addresses. A user can target loopback, RFC1918, or cloud-metadata
endpoints (`169.254.169.254`), and HTTP redirects can bounce a public URL to an internal one.
`CheckResult.Up`/`StatusCode` then act as an oracle for internal-service probing.

**Why it matters:** this is a ready-made SSRF proxy — cloud-credential theft and internal
enumeration once the API is exposed. The product's whole job is fetching user URLs, so this
needs an explicit control, not removal.

**Fix (layered):** (1) custom `DialContext` on both the dialer and HTTP transport that resolves
the host and rejects loopback/link-local/private/multicast IPs; (2) `CheckRedirect` that
re-applies the IP check on each hop (or disallows cross-host redirects); (3) reject literal
private/loopback IPs in `Target.Validate()` at creation time (defense-in-depth; runtime check
still required for DNS rebinding). Make the policy configurable (some users legitimately monitor
internal hosts) — e.g. an allow-internal flag.

> **Caveat for the maintainer:** this is the one finding I'd resolve before the API ships, but
> it does **not** block landing Tasks 1–4 on the branch, since nothing is network-exposed yet.
> Recommend pairing it with Task 5 (or a dedicated hardening task) before exposure.

---

## Should-fix

### S1. Per-target `IntervalSeconds`/`TimeoutSeconds` have no upper/lower bounds
`internal/monitor/types.go:62-72` — *security* (amplifies B1)

`Validate()` only checks `> 0`. `interval_seconds=1` hammers a target every tick;
`timeout_seconds=3600` pins a worker for an hour. Combined with many targets this saturates the
pool (self-DoS), and high-frequency probing amplifies the SSRF risk.

**Fix:** add a floor on interval (e.g. ≥ 5s) and a ceiling on timeout (e.g. ≤ 300s); consider
sourcing the bounds from `Config`.

### S2. Unbounded target count
`internal/store/memory.go:64-73` — *security*

`CreateTarget` has no cap. Each target allocates a ring of `HistorySize` results; unbounded
creation (with no auth yet) is an OOM vector.

**Fix:** add `MaxTargets` to `Config` (default ~10k) and enforce in `CreateTarget`. Pair with
rate-limiting at the API layer (Task 5).

### S3. Raw error strings stored in `CheckResult.Error` leak internal topology
`internal/monitor/check.go:53-55,72-74` — *security*

`res.Error = err.Error()` keeps the full `*url.Error`/`*net.OpError` text (resolved IP, port, OS
message). Once the API returns results, callers see internal addresses and service names.

**Fix:** classify into a small user-facing set (`timeout`, `connection_refused`,
`dns_failed`, `tls_error`, `unexpected_status`); log the raw error server-side only.

### S4. HTTP target address allows embedded credentials
`internal/monitor/types.go:52-56` — *security*

`url.Parse` accepts `http://user:pass@host`; the creds are stored and sent on every request,
and would leak into logs/error strings.

**Fix:** reject `u.User != nil` in `Validate()`.

### S5. `dispatchDue` silently swallows the `ListTargets` error
`internal/monitor/scheduler.go:154-158` — *code* (also flagged by architecture, performance)

`if err != nil { return }` with no logging. In-memory never errors, but the interface exists for
the Postgres swap, where a transient failure would silently stop **all** dispatching every tick.
Violates the project's "no silent failures" rule.

**Fix:** thread a `*slog.Logger` into `Service`/`Options` and log at the dispatch site. If
deferring until slog is wired (Task 6), leave an explicit `TODO(task6)` so it isn't lost.

### S6. `DEFAULT_INTERVAL` / `DEFAULT_TIMEOUT` not validated as `> 0`
`internal/config/config.go:44-52` — *code*

`WorkerCount`/`HistorySize`/`SchedulerTick` get `> 0` guards; the two default durations don't.
`DEFAULT_TIMEOUT=0s` makes every check deadline fire immediately — opaque universal failure.

**Fix:** add the same guards (and a `config_test.go` case for each).

### S7. `ListTargets` sorts on every scheduler tick
`internal/store/memory.go:85-98` — *performance* (also architecture nit)

`dispatchDue` calls `ListTargets()` every tick (default 1s); it copies + `sort.Slice`es the full
target set under RLock, blocking writers for the sort's duration. The scheduler doesn't need
order. Bites around ~500–1,000 targets.

**Fix:** give the scheduler an unsorted listing (separate method or `ordered bool`); sort only on
the API path. Also fixes the architectural smell of the store owning a presentation concern.

### S8. `AddResult` serializes all result writes through one global mutex
`internal/store/memory.go:112-121` — *performance*

Every worker takes the store's write `Mutex` to write into an independent per-target ring. At
~100+ targets with short intervals, completions queue behind one lock unnecessarily.

**Fix:** per-target mutex inside the ring (outer RLock to look up the ring, inner lock to write);
outer write lock only for map insert/delete.

### S9. HTTP client uses default `MaxIdleConnsPerHost` (2)
`internal/monitor/check.go:22-25` — *performance*

Default transport caps idle conns per host at 2; multiple workers checking the same host
re-handshake instead of reusing connections, inflating measured latency.

**Fix:** clone `http.DefaultTransport`, set `MaxIdleConnsPerHost` ≈ worker count.

### S10. (shutdown) Workers don't drain buffered jobs; `Start`/`Stop` `cancel` field is unsynchronized
`internal/monitor/scheduler.go:121-134,183-205` — *architecture*

Two related shutdown concerns: (a) on `ctx.Done` workers may exit while jobs sit in the buffered
channel — those checks silently don't run and `inflight`/`nextDue` keep stale entries (the plan
called for draining/closing `jobs`). (b) `s.cancel` is written in `Start` and read in `Stop`
without synchronization; safe only if both are called from the same goroutine — fragile once
`main` (Task 6) calls `Stop` from a signal handler.

**Fix:** scheduler closes `jobs` after its loop exits; workers `for t := range s.jobs` to drain
before returning. Guard `s.cancel` with the existing mutex (or document single-goroutine usage).

### S11. `store.New` / `newRing` panic if `historySize <= 0`
`internal/store/memory.go:16-18,46-52` — *code*

`make([]CheckResult, size)` panics on negative; size 0 → `% 0` divide-by-zero on first `add`.
`config.Load` guards it today, but the invariant lives in another package and a future
caller/test could trip a non-obvious panic.

**Fix:** document the precondition on `New` (and/or a defensive guard).

---

## Nits

- **N1. Committed `claude-mem` stub files** (`internal/CLAUDE.md`, `internal/config/CLAUDE.md`,
  `internal/monitor/CLAUDE.md`, `internal/store/CLAUDE.md`, `plans/CLAUDE.md`) — *code, architecture*.
  Empty auto-generated `<claude-mem-context>` stubs swept into commit `3b51551`. No value; add a
  scoped `.gitignore` (the repo has none) and `git rm` the tracked ones. **Don't** sweep the root
  `CLAUDE.md` (intentional, tracked).
- **N2. `CheckResult.Latency`/`Stats` serialize as nanosecond integers** (`types.go:79-104`) —
  *architecture*. `time.Duration` JSON is a raw int64. Already planned to be fixed by the ms DTOs
  in Task 5; calling out so the JSON contract is set before external clients exist.
- **N3. Body drain limit of 1 MB is generous** (`check.go:58`) — *security, performance*. Only
  needed for keep-alive reuse; 32–64 KB suffices and halves per-check memory/IO exposure.
- **N4. Duplicate clock field** (`scheduler.go:36-39`) — *architecture*. `opts.Now` and `s.now`
  both hold the clock; only `s.now` is read. Drop one to avoid a maintenance trap. Consider
  renaming the exported `Options.Now` to `Clock` with a "testing-only; leave nil in prod" note.
- **N5. `runCheck` deleted-while-in-flight handling is correct but implicitly coupled**
  (`scheduler.go:195-205`) — *code, architecture*. Relies on `ListTargets` never returning
  deleted targets; a one-line comment documenting the assumption would harden it.
- **N6. Exported getter doc comments restate the signature** (`types.go:40-44`) — *code*. Borderline
  against the strict comment policy; Go convention favors documenting exported symbols, so a
  judgment call — trim only the purely echoing ones.
- **N7. Test gaps** (*code*): single-successful-sample percentile (`n==1`) untested;
  `TestServiceInFlightDedup` uses a fixed `time.Sleep(40ms)` that can only false-pass under load,
  not false-fail. Both low priority.

---

## What's clean (worth keeping)

- Dependency direction is textbook and cycle-free: `monitor` defines the `Store` interface +
  domain types; `store` implements it; `monitor` never imports `store`. Postgres swaps in with no
  changes to `monitor`/`api`. *(architecture)*
- `monitor.Service` cohesion (CRUD + scheduler + stats) is appropriate for this scope; the natural
  split point only appears when auth/alerting needs to intercept the loop. *(architecture)*
- Scheduler lock discipline: mark-in-flight under lock, send outside it, ctx-aware backpressure;
  deleted-while-in-flight does not resurrect scheduling state. *(code, architecture)*
- `ComputeStats` is a pure function; ring buffer is fully private to the store. *(architecture)*
- Scan-based dispatch is the right call below ~1k targets; the heap tradeoff is already documented
  in the plan. *(performance)*

---

## Verdict

**Core logic is sound, idiomatic, and faithful to the plan — safe to continue building on.**
There are **no blockers to landing Tasks 1–4 on the branch** (nothing is network-exposed yet),
but **B1 (SSRF) must be fixed before the API is exposed**, and S1–S4 (input bounds, target cap,
error sanitization, URL creds) should land with or before Task 5. S5–S11 are correctness/perf
hardening worth doing before production. Nits at discretion.

**Recommendation:** proceed to Task 5, fold a hardening task (B1–S4) in before exposing the
server, and address S5/S6/S10 (silent error, config guards, shutdown drain) opportunistically as
they're cheap. The maintainer decides scope and timing.
