# Decision 001: choices that changed during the first build

Date: 2026-11-02.

| Topic | Plan said | Built | Why |
|---|---|---|---|
| SQL access | sqlc | Hand-written pgx | About 100 queries, and row-level security already makes the database the safety net. sqlc would need a code generation step in every build. Revisit if queries multiply. |
| API server | Generated from OpenAPI | Hand-written chi handlers, with `docs/openapi.yaml` written by hand | A generated server would've forced a rewrite of working handlers. The cost is that the spec can drift, so it needs checking in CI later. |
| Job queue | River | Small outbox tables with `FOR UPDATE SKIP LOCKED` | Notifications, polls and checks all fit this pattern, with one fewer dependency. |
| Alert expressions | `expr` | A fixed set of rule kinds | Fixed kinds can be previewed and explained in the UI. Free-form expressions may be needed later. |
| Status of metrics store | Benchmark against TimescaleDB | VictoriaMetrics, without the comparison | TimescaleDB can't be installed here without root. The load test measures VictoriaMetrics alone, so the comparison is still open. |
| Remote collectors | NATS leaf nodes | Collectors that claim work and post results over HTTPS, with a disk spool | Needs only an outbound HTTPS port from the site, and no message broker to run. Sharing work through the same row claims as local polling gives failover without a coordinator. A collector receives the SNMP credentials of its site, held in memory only, so its token must be treated as a secret. Revisit if streaming volume outgrows HTTP batches. |
| Web UI | Generated API client | Hand-written fetch helpers and types | Same reason as the API server. |
