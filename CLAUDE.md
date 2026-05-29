# pulse — project notes
- Module: github.com/<your-gh-username>/pulse. Go 1.22+ (stdlib ServeMux routing, no framework).
- Errors: explicit `error` returns for expected/recoverable failures (the Result-type analog);
  panic/recover only for truly unrecoverable conditions. Idiomatic Go over my cross-language defaults.
- Architecture: thin HTTP handlers; checking + scheduling logic in internal/monitor;
  storage behind an interface (in-memory now, Postgres-ready later).
