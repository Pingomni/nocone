# Tool choices

Versions, licenses and activity were checked on GitHub and go.dev on 2026-11-02, except where
noted. Re-check licenses before adding a dependency.

## Core

| Need | Choice | Version | License | Why |
|---|---|---|---|---|
| Language | Go | 1.27.3 | BSD-3-Clause | Current stable release |
| SNMP | [gosnmp](https://github.com/gosnmp/gosnmp) | v1.47.0 | BSD-style | Get, Walk, BulkWalk, traps, v2c and v3 |
| Relational DB | PostgreSQL | current major | PostgreSQL | Partitioning, JSONB, strong tooling |
| DB driver | [pgx](https://github.com/jackc/pgx) | v5.11.0 | MIT | Native, fast PostgreSQL driver |
| SQL code generation | [sqlc](https://github.com/sqlc-dev/sqlc) | v1.31.1 | MIT | Type-safe Go from plain SQL |
| Migrations | [goose](https://github.com/pressly/goose) | v3.29.0 | MIT | Simple, embeddable |
| Time series | [VictoriaMetrics](https://github.com/VictoriaMetrics/VictoriaMetrics) | v1.155.0 | Apache-2.0 | Single binary, written in Go, handles high cardinality |
| Background jobs | [River](https://github.com/riverqueue/river) | v0.51.0 | MPL-2.0 | Jobs commit in the same PostgreSQL transaction |
| HTTP router | [chi](https://github.com/go-chi/chi) | v5.5.0 | MIT | Small, works with the standard library |
| API | [oapi-codegen](https://github.com/oapi-codegen/oapi-codegen) | v2.8.2 | Apache-2.0 | Generates server code from OpenAPI |
| Alert expressions | [expr](https://github.com/expr-lang/expr) | v1.17.8 | MIT | Safe, sandboxed expressions |

## Protocols and collection

| Need | Choice | Version | License | Note |
|---|---|---|---|---|
| Ping | [pro-bing](https://github.com/prometheus-community/pro-bing) | v0.9.1 | Apache-2.0 | Prometheus community project |
| Streaming telemetry | [gnmic](https://github.com/openconfig/gnmic) | v0.49.1 | Apache-2.0 | Has a Go API for gNMI |
| Syslog parsing | [go-syslog](https://github.com/leodido/go-syslog) | v4.6.0 | MIT | RFC 3164 and 5424; small project with 91 stars, so plan for a fork |
| Flow | [goflow2](https://github.com/netsampler/goflow2) | check at use | BSD-3-Clause | NetFlow, sFlow, IPFIX; optional |
| MIB parsing | [gosmi](https://github.com/sleepinggenius2/gosmi) | no releases | MIT | **Risk:** last push April 2024. Use only in dev tooling, not at runtime. Evaluate against `hallidave/mibtool` |

## Enterprise additions

| Need | Choice | Version | License | Note |
|---|---|---|---|---|
| Messaging | [NATS Server](https://github.com/nats-io/nats-server) | v2.15.2 | Apache-2.0 | JetStream, leaf nodes at remote sites |
| Logs, flows, events | [ClickHouse](https://github.com/ClickHouse/ClickHouse) | v26.10 | Apache-2.0 | Optional at small sites |
| PostgreSQL HA | [Patroni](https://github.com/patroni/patroni) | v4.1.5 | MIT | Used with PgBouncer (not re-checked) |
| Internal API | [connect-go](https://github.com/connectrpc/connect-go) | check at use | Apache-2.0 | gRPC-compatible |
| SAML | [crewjam/saml](https://github.com/crewjam/saml) | no releases | BSD-2-Clause | Last push January 2026; security-review it or plan a fork |
| Secrets store | OpenBao or HashiCorp Vault | not checked | not checked | Optional adapter; check Vault's license before bundling |

GitHub's rate limit stopped the checks for OpenBao, Vault, PgBouncer and opentelemetry-go, so
those still need checking.

Installed in `web/` on 2026-11-02: react 19.3.1 (MIT), uplot 1.6.32 (MIT), echarts 6.1.0
(Apache-2.0), cytoscape 3.34.4 (MIT), react-grid-layout 2.3.0 (MIT), vite 8.3.5 (MIT).

## Web UI

Replaces the earlier `templ` + `htmx` choice. See [enterprise-plan.md](enterprise-plan.md).

| Need | Choice | License | Why |
|---|---|---|---|
| Build tool | [Vite](https://github.com/vitejs/vite) with React and TypeScript | MIT | React license not re-checked |
| Server data | [TanStack Query](https://github.com/TanStack/query) | MIT | Caching and refetching |
| Large tables | [TanStack Table](https://github.com/TanStack/table) | MIT | Headless, works with virtualisation |
| Components | [shadcn/ui](https://github.com/shadcn-ui/ui) | MIT | Source lives in our repo, so the design stays ours |
| Time series charts | [uPlot](https://github.com/leeoniya/uPlot) | MIT | Very fast for large series |
| Dashboards, other charts | [ECharts](https://github.com/apache/echarts) | Apache-2.0 | Only where uPlot doesn't fit |
| Network maps | [Cytoscape.js](https://github.com/cytoscape/cytoscape.js) | MIT | Graph layouts and interaction |

## Auth

| Need | Choice | License |
|---|---|---|
| SSO | [go-oidc](https://github.com/coreos/go-oidc) | Apache-2.0 |
| LDAP / AD | [go-ldap](https://github.com/go-ldap/ldap) | check at use (reported as non-standard by GitHub) |

## Engineering

| Need | Choice | License | Note |
|---|---|---|---|
| Linting | [golangci-lint](https://github.com/golangci/golangci-lint) v2.15.0 | GPL-3.0 | Dev tool only, not linked into the product |
| Releases | [GoReleaser](https://github.com/goreleaser/goreleaser) v2.19.0 | MIT | Binaries, deb and rpm, containers |
| Integration tests | [testcontainers-go](https://github.com/testcontainers/testcontainers-go) | MIT | Real PostgreSQL and VictoriaMetrics in tests |
| Logging and traces | `log/slog`, OpenTelemetry | | Standard library plus OTel; OTel not version-checked here |

Vulnerability scanning with `govulncheck`, and a device simulator such as SNMPsim, were not
version-checked here.

## Decisions on alternatives

| Choice | Rejected | Reason |
|---|---|---|
| VictoriaMetrics | RRD | The bottleneck we want to remove |
| VictoriaMetrics | TimescaleDB | Attractive as one database, but likely more storage and tuning. Worth including in the benchmark |
| VictoriaMetrics | ClickHouse | Strong, but heavier to run for small sites |
| VictoriaMetrics | InfluxDB | Not evaluated in depth; VictoriaMetrics covers the need |
| PostgreSQL | MySQL | Better partitioning and JSONB, and River requires it |
| River for background jobs, NATS for collectors | One tool for both | They suit different jobs: transactional jobs vs high-volume site-to-core messages |
| React SPA | templ + htmx | Enterprise dashboards, rule editors and maps need rich client state |
| Modular monolith | Microservices | Roles scale separately without the operating cost of many services |
| Go-native SNMP | Net-SNMP via cgo or exec | Would keep the overhead we want to remove |

**Storage caveat:** the comparisons I found were mostly written by vendors, and none tested
network monitoring workloads. So Phase 0 includes a benchmark that could change this choice.

## Sources

- [Go release history](https://go.dev/doc/devel/release)
- [Uptrace: high-cardinality time-series databases](https://uptrace.dev/comparisons/high-cardinality-time-series-databases)
- [VictoriaMetrics documentation](https://docs.victoriametrics.com/Single-server-VictoriaMetrics.html)
- [River: a fast, robust job queue for Go + Postgres](https://brandur.org/river)
- [hallidave/mibtool](https://pkg.go.dev/github.com/hallidave/mibtool/smi)
