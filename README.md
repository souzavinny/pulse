# pulse

A concurrent uptime + latency monitor API in Go. Register HTTP(S) or TCP targets; pulse checks
them on a per-target schedule using a bounded worker pool and exposes uptime and latency stats
over a small REST API. Storage is in-memory behind an interface (Postgres-ready).

Built with the standard library only — `net/http` (ServeMux routing), no framework.

## Quick start

```sh
go build -o pulse ./cmd/pulse
./pulse                 # listens on :8080
```

```sh
# register a target (checked every 30s by default)
curl -XPOST localhost:8080/targets \
  -d '{"name":"example","type":"http","address":"https://example.com"}'

# list targets with their last status
curl localhost:8080/targets

# uptime + latency stats for a target
curl localhost:8080/targets/<id>/stats
```

## Configuration

All settings come from the environment; every value has a default.

| Variable | Default | Meaning |
|----------|---------|---------|
| `PORT` | `8080` | HTTP listen port |
| `WORKER_COUNT` | `10` | check workers (1..1024) |
| `HISTORY_SIZE` | `100` | results retained per target (1..100000) |
| `MAX_TARGETS` | `10000` | maximum registered targets |
| `SCHEDULER_TICK` | `1s` | how often the scheduler looks for due checks |
| `DEFAULT_INTERVAL` | `30s` | check interval when omitted (must be ≥ 5s) |
| `DEFAULT_TIMEOUT` | `5s` | per-check timeout when omitted (must be ≤ 300s) |
| `ALLOW_INTERNAL_TARGETS` | `false` | allow checking loopback/private/link-local addresses |

**SSRF protection:** by default pulse refuses to probe loopback, private (RFC1918/RFC4193),
link-local (including the cloud metadata endpoint `169.254.169.254`), and multicast addresses —
the guard runs on the resolved IP, so it also covers HTTP redirects and DNS rebinding. Set
`ALLOW_INTERNAL_TARGETS=true` to monitor internal hosts.

## API

Interactive docs are served by the running binary:

- **Swagger UI:** <http://localhost:8080/docs> — browse and try the endpoints.
- **OpenAPI spec:** <http://localhost:8080/openapi.json> (OpenAPI 3.0.3).

The spec is embedded in the binary; a test keeps its documented paths in sync with the routes.

| Method & path | Description | Success |
|---------------|-------------|---------|
| `POST /targets` | create a target | `201` |
| `GET /targets` | list targets (with last status), oldest-first | `200` |
| `GET /targets/{id}` | get one target | `200` |
| `DELETE /targets/{id}` | remove a target (drops its history) | `204` |
| `GET /targets/{id}/results?limit=N` | recent check results, newest-first | `200` |
| `GET /targets/{id}/stats` | computed uptime + latency stats | `200` |
| `GET /healthz` | service liveness | `200` |

Errors: `400` invalid body/target, `404` unknown target, `429` target limit reached.

### Target fields

```jsonc
{
  "name": "example",            // required
  "type": "http",               // "http" or "tcp"
  "address": "https://x.com",   // http(s) URL, or host:port for tcp
  "interval_seconds": 30,       // optional, defaults to DEFAULT_INTERVAL, min 5
  "timeout_seconds": 5,         // optional, defaults to DEFAULT_TIMEOUT, max 300
  "expected_status": 200        // optional (http); 0/omitted = any 2xx is "up"
}
```

A TCP target is "up" when the connection succeeds within the timeout. Latency is reported in
**milliseconds**; latency percentiles are computed over successful checks only.

> **Note:** stats reflect the last `HISTORY_SIZE` checks (a sliding window), not all-time — the
> in-memory store keeps a bounded ring buffer per target. Historical queries are a job for the
> future Postgres backend.

## Architecture

- `internal/monitor` — domain types, the `Store` interface, HTTP/TCP checkers, stats, and the
  `Service` (scheduler + bounded worker pool). A single scheduler scans for due targets each tick
  and dispatches them to the pool; in-flight dedup prevents pile-up.
- `internal/store` — in-memory `Store` implementation (per-target ring buffer).
- `internal/api` — thin HTTP handlers over the `Service`.
- `internal/config` — environment configuration.
- `cmd/pulse` — wiring + graceful shutdown.

## Development

```sh
./.claude/gate.sh      # gofmt, go vet, go build, go test -race
go test ./... -bench . # includes the concurrent-write benchmark
```
