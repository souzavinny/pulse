# pulse — review-fix implementation report

Addresses every finding in `reports/pulse-core-review.md`. Each fix shipped with a test that
**confirms the behavior** (verified failing on the pre-fix code, then made to pass), and the
whole set was re-checked by a 7-agent adversarial verification workflow that tried to break each
fix and prove each test genuinely discriminates fixed-vs-unfixed code.

**Status:** full gate green (`gofmt`, `go vet`, `go build`, `go test -race`). All findings
fixed except **N2**, deliberately deferred to Task 5 (rationale below).

## Confirm-then-fix methodology

A throwaway `confirm_findings_test.go` first reproduced the behavioral findings against the
unfixed code — all red, e.g. `CONFIRMED S3: error string leaks host "127.0.0.1": "dial tcp
127.0.0.1:53068: connect: connection refused"`. The temp tests were then replaced with
permanent tests and the fixes applied.

## Findings & fixes

| ID | Fix | Test(s) | Verifier |
|----|-----|---------|----------|
| **B1 SSRF** | `guardControl` Dial hook wired into **both** the TCP dialer and the HTTP transport's `DialContext` (runs post-resolution → covers redirects + DNS-rebinding); `isBlockedIP` blocks loopback/link-local (incl. `169.254.169.254`)/multicast/RFC1918/RFC4193/unspecified. Off by default; `ALLOW_INTERNAL_TARGETS` opts in. | `TestCheckBlocksInternalBydefault`, `TestIsBlockedIP` | confirmed — adversarial bypasses (IPv4-mapped IPv6, `0.0.0.0`, ULA, redirect-to-internal) all defended |
| **S1 bounds** | interval ≥ 5s, timeout 1..300s in `Target.Validate` | `TestTargetValidate` (floor/ceiling, at-boundary) | confirmed — no off-by-one |
| **S2 target cap** | `MaxTargets` enforced in store → `ErrLimitReached`; delete frees a slot | `TestCreateTargetLimit` | confirmed |
| **S3 error leak** | `classifyError` → fixed categories (`timeout`/`connection_refused`/`dns_failed`/`tls_error`/`blocked`/`request_failed`); raw `err.Error()` never stored | `TestCheckErrorIsClassifiedNotLeaked` | confirmed — `errBlockedAddress` unwraps through the net/http chain |
| **S4 URL creds** | reject `u.User != nil` | `TestTargetValidate` | confirmed — user-only / empty-pass / path-`@` all handled correctly |
| **S5 silent error** | injectable `slog` logger; `dispatchDue` logs list errors, `runCheck` logs store errors (except `ErrNotFound`) | `TestServiceLogsListError`, **`TestServiceLogsStoreError`** (added after verifier flagged the store-error branch was uncovered) | confirmed |
| **S6 config guards** | `DEFAULT_*` > 0, worker/history ceilings, `MaxTargets`, `AllowInternalTargets`; secure default | `TestLoadDefaults/Overrides/Invalid` | confirmed |
| **S7 hot-path sort** | insertion-order listing via `order` slice; no per-tick sort | `TestListTargetsInsertionOrder` | confirmed — discriminates on logic (equal timestamps) |
| **S8 lock contention** | per-`ring` mutex; store RLock only for lookup | `TestConcurrentAccess` (-race) + **`BenchmarkConcurrentAddResult`** (added) | fix confirmed; the unit test proves race-freedom but not the non-serialization goal — the benchmark documents it |
| **S9 conn reuse** | `MaxIdleConnsPerHost` from constructor | `TestNewCheckerTransportTuning` (incl. `<=0` branch, added) | confirmed |
| **S10 shutdown** | `scheduleLoop` closes `jobs` (single sender); workers drain queued targets without executing on cancel; cancel read/written under mutex; idempotent + pre-Start-safe Stop. **`wg.Add` moved inside the lock** to fix a residual WaitGroup race the verifier found. | `TestServiceShutdownDoesNotRunQueuedChecks`, `TestServiceStopBeforeStartIsSafe`, `TestServiceDoubleStopIsSafe`, **`TestServiceConcurrentStartStop`** (added, 50× under -race) | confirmed after the WaitGroup fix |
| **S11 New guard** | `New(historySize<=0)` panics eagerly | `TestNewPanicsOnZeroHistory` | confirmed |
| **N1 hygiene** | removed 3 tracked claude-mem stubs; `.gitignore` ignores `**/CLAUDE.md` (keeps root) + `/pulse` | — | confirmed (`git ls-files`/`check-ignore`) |
| **N3 drain** | 1 MB → 32 KB (`bodyDrainLimit`) | — | confirmed |
| **N4 dup field** | flattened `opts`+`now` into discrete fields | — | confirmed |
| **N5 comment** | documents the deleted-while-in-flight invariant | — | confirmed |
| **N6 comments** | trimmed echoing getter docs | — | confirmed |
| **N7 stats test** | single-sample percentile collapse | `TestComputeStatsSingleSample` | confirmed — mutation (off-by-one rank) panics on n=1 |

## Gaps the verification workflow found and I then closed

1. **S10 WaitGroup race (real bug).** `Start` called `wg.Add` outside the mutex while `Stop`
   called `wg.Wait`; concurrent `Start‖Stop` tripped `-race` ~1/50. Fixed by adding the full
   count inside the locked region (ordered before any `Wait` via the shared mutex). New
   `TestServiceConcurrentStartStop` runs 50 iterations under `-race` and is clean.
2. **S5 store-error log uncovered.** The fake only returned `ErrNotFound`. Added an injectable
   `AddResult` error and `TestServiceLogsStoreError`.
3. **S8 non-discriminating test.** Added `BenchmarkConcurrentAddResult`; kept the `-race` test
   for correctness. (Honest note: a perf property like "doesn't serialize" is shown by benchmark,
   not a pass/fail unit test.)
4. **Config/bounds consistency.** A `DEFAULT_INTERVAL` below the 5s floor would fill in and then
   fail `Validate` on every default-valued target (confusing 400). Config now validates the
   defaults against `monitor.MinIntervalSeconds`/`MaxTimeoutSeconds` at load (dependency points
   inward, config → monitor). Plus the S9 `<=0` branch is now tested.

## Deferred / noted (not fixed)

- **N2 — `time.Duration` JSON as nanoseconds.** Deferred to Task 5. The verifier confirmed
  (repo-wide grep) that **nothing currently imports `encoding/json`** — no code marshals these
  domain types — so there is no live bug. The fix is the ms-DTO layer planned for the HTTP API;
  adding `MarshalJSON` to domain types now would be speculative transport/domain coupling.
- **CGNAT `100.64.0.0/10` (RFC6598)** is not blocked (stdlib `IsPrivate` excludes it). B1 didn't
  require it; flag if defense-in-depth against shared-address-space SSRF is wanted.
- **`MaxTargets` has no upper ceiling.** It doesn't pre-allocate (the map grows lazily) and is the
  operator's deliberate cap, unlike `WorkerCount` (which spawns goroutines).
- **`MaxTargets` / `AllowInternalTargets` not yet wired into a runtime consumer.** They're consumed
  by `store.New` and `monitor.NewChecker` respectively, which `cmd/pulse/main.go` wires up in
  **Task 6** (not yet built). Until then the config fields are validated but inert.

## Files touched

`internal/config/config.go` (+test), `internal/monitor/{types,check,scheduler}.go` (+tests),
`internal/store/memory.go` (+test), `.gitignore` (new), removed `internal/{config,monitor,store}/CLAUDE.md`.
