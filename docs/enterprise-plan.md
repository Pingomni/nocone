# Enterprise build plan

**Goal:** an enterprise network monitoring platform that takes product ideas from tools like
Observium and is built entirely from our own code. It should run reliably for large,
multi-site organisations with strict security requirements.

**Rule:** we reuse ideas, such as auto-discovery, device health pages and alerting on entities.
We do not reuse code, schema, definitions or UI. See [licensing.md](licensing.md).

This plan replaces earlier choices where they conflict. All sizes, team numbers and dates here
are planning estimates to validate, not measurements.

## What "enterprise" requires

| Area | Requirement |
|---|---|
| Availability | No single point of failure; survives losing a node or a site link; zero-downtime upgrades |
| Scale | 50,000 devices and millions of ports, by adding nodes |
| Multi-site | Remote collectors behind firewalls that buffer data during an outage |
| Tenancy | Organisation → site → device group, with data isolation for MSPs and large companies |
| Identity | SSO (OIDC, SAML), SCIM, MFA, LDAP/AD, granular roles |
| Security | Encryption everywhere, external secret stores, full audit log, signed releases, SBOM |
| Compliance | SOC 2 and ISO 27001 readiness; FIPS 140-3 mode; air-gapped install |
| Integrations | Public API, ServiceNow, Jira, PagerDuty, Slack, Teams, NetBox, Splunk, Grafana, Kafka |
| Operations | Kubernetes and Linux packages, backup and restore, runbooks, LTS releases, support process |
| Reporting | SLA and availability reports, capacity forecasts, scheduled PDF and CSV exports |

## Recommended stack

### Backend: Go 1.27, as a modular monolith

One codebase and one binary, with roles that can scale separately:

| Role | Job |
|---|---|
| `api` | Public REST API, internal API, serves the web UI |
| `scheduler` | Decides what to poll and when; leader-elected for HA |
| `collector` | Talks to devices: SNMP, gNMI, ICMP, API, agent |
| `ingest` | Receives syslog, traps and flows |
| `processor` | Validates, normalises and stores results; updates inventory |
| `alert` | Evaluates rules and manages alert state |
| `notifier` | Delivers notifications, with retries and escalation |
| `worker` | Reports, housekeeping, discovery and other background jobs |

We should avoid separate microservices at the start. They add a large operating cost without
adding anything that roles don't provide. Modules have strict internal boundaries, so one can be
split out later if needed.

- **Public API:** REST with OpenAPI, using `chi` and `oapi-codegen`.
- **Internal API:** Connect/gRPC with mTLS.
- **Messaging:** NATS JetStream between collectors and the core.
- **Background jobs:** River on PostgreSQL.

### Databases: use three, each for one job

| Data | Database | HA and scale | Why |
|---|---|---|---|
| Inventory, config, users, alert state | **PostgreSQL** | Patroni, PgBouncer, row-level security for tenants | Transactions and relationships |
| Metrics | **VictoriaMetrics cluster** | Replication, separate storage and query nodes | High-cardinality numeric data at low storage cost |
| Syslog, traps, flows, long-term events | **ClickHouse** | Replicated shards | Fast search and aggregation over billions of rows |
| Config backups, reports, database backups | **S3-compatible object storage** | Provider-managed | Cheap, durable files |

Small installs can run PostgreSQL and single-node VictoriaMetrics only, with syslog in PostgreSQL
partitions. We keep ClickHouse optional, because it's a real operating burden for a small site.

The VictoriaMetrics vs TimescaleDB benchmark in Phase 0 is still required before this is final.

### Frontend: React and TypeScript

**This changes my earlier suggestion of `templ` + `htmx`.** That was right for a small team. An
enterprise UI needs dashboard builders, alert rule editors, live topology maps and very large
tables, which involve a lot of client-side state.

| Need | Choice |
|---|---|
| App | React, TypeScript, Vite |
| Server data | TanStack Query, with an API client generated from OpenAPI |
| Large tables | TanStack Table with virtualised rows |
| Components | shadcn/ui, Tailwind, as our own original design system |
| Time series charts | uPlot, for dense data |
| Other charts | ECharts |
| Topology | Cytoscape.js |
| Live updates | Server-Sent Events, simpler than WebSockets and sufficient here |

The UI uses only the public API, so anything the UI can do, customers can automate. The built files
are embedded in the Go binary.

### Monitor engine: build the core ourselves

```
                     Scheduler (HA, leader-elected)
                             │ assigns work
                             ▼
 Remote site          NATS JetStream ◄──── leaf node buffers during an outage
 ┌───────────┐               ▲
 │ Collector ├───────────────┤ inventory and state results
 │  pool     │               ▼
 │           │           Processor ──► PostgreSQL
 │  vmagent  ├──metrics──► VictoriaMetrics ◄── Alert engine ──► Notifier
 └─────┬─────┘                                     ▲
       │ SNMP, gNMI, ICMP, API                     │
    Devices ── syslog, traps, flows ──► Ingest ──► ClickHouse
```

**Build ourselves.** This is the product, and no existing tool does it:

- **Scheduler:** per-metric intervals, even load across time, sharding by site and capacity, and reassignment when a collector dies.
- **Collector:** connection limits per device, adaptive timeouts and bulk size, isolation so one bad device can't slow others.
- **Device profiles:** YAML with inheritance, tests and provenance. Go plugins only where YAML can't express the logic.
- **Discovery:** identify device, find entities, track changes, build topology.
- **Alert engine:** rules attached to devices and entities, with a state machine, dependencies, maintenance windows and escalation.

**Reuse.** These are solved problems:

| Job | Tool |
|---|---|
| SNMP protocol | gosnmp |
| Streaming telemetry | gnmic / openconfig |
| Ping | pro-bing |
| Flow decoding | goflow2 |
| Metrics delivery and disk buffering at each site | vmagent |
| Rule expressions | expr, plus MetricsQL for time windows |

We don't use `vmalert` as the alert engine, because alerts need inventory context, device
dependencies and maintenance windows. We also don't build on Zabbix or Telegraf, because the engine
and data model are what make this product different.

### Security and platform

| Need | Choice |
|---|---|
| SSO | go-oidc, crewjam/saml (low recent activity, so review or plan to fork it) |
| Secrets | Built-in envelope encryption, plus an adapter for external stores (OpenBao, HashiCorp Vault, cloud KMS) |
| Service-to-service | mTLS with short-lived certificates |
| Deployment | Helm chart, deb/rpm, Docker Compose for small sites |
| Observability | OpenTelemetry, Prometheus metrics, `log/slog` |
| Supply chain | SBOM, signed releases, govulncheck, dependency license checks |

## Size tiers (targets)

| Tier | Devices | Deployment |
|---|---:|---|
| Small | Up to 1,000 | One server: all roles, PostgreSQL, VictoriaMetrics |
| Medium | Up to 10,000 | 3-node HA, remote collectors, ClickHouse optional |
| Large | Up to 50,000+ | Kubernetes, clustered databases, multiple sites and regions |

## Team

Three people can't build this to enterprise standard in a reasonable time. Suggested core team of
**8 to 10**:

| Role | Count |
|---|---:|
| Tech lead / architect | 1 |
| Backend (engine, data) | 3 |
| Frontend | 2 |
| Network engineer (profiles, lab) | 1–2 |
| QA / SRE / DevOps | 1 |
| Product manager / designer | 1 |

Add a security lead and support staff near general availability. The network engineer is the role
that's easiest to underrate, since device behaviour decides whether the data can be trusted.

## Delivery stages

| Stage | Months | Result | Exit test |
|---|---:|---|---|
| 0. Foundation | 1–2 | Legal review, benchmarks, CI, lab, design system start | Storage decision recorded, lawyer sign-off |
| 1. Engine | 3–5 | Scheduler, collectors, profiles, metrics pipeline | 5,000 simulated devices for 7 days, no missed cycles |
| 2. MVP | 6–10 | Discovery, core health, UI, alerts, basic RBAC, SSO | Design partner relies on it for 30 days |
| 3. Enterprise core | 11–16 | HA, remote sites, tenancy, audit, syslog, traps, routing domains, integrations, reports | Survives failure tests; 3 design partners in production |
| 4. GA | 17–24 | 50,000-device test, security audit, SOC 2 work, upgrades, docs, support | Targets met, audit findings fixed |

Detailed tasks are in [TODO.md](../TODO.md).

## Build these in from the first day

These are very expensive to add later:

1. `tenant_id` on every tenant-owned table, with row-level security.
2. Permission checks in one place on every API call.
3. A stateless API and scheduler, so that HA doesn't need a redesign.
4. Idempotent processing, so that redelivered collector messages don't corrupt data.
5. Backward-compatible schema migrations, so that upgrades need no downtime.
6. Audit logging on every configuration change.
7. Storage behind interfaces, so a benchmark result can change the choice.
8. Provenance and recorded tests for every device profile.

## Main risks

| Risk | Response |
|---|---|
| Copyright claim | Own code only, documented process, lawyer review |
| Device coverage trails the engine | Generic fallback, focus on customer demand, capture tool |
| Stack is heavy for small sites | Small tier stays one server, ClickHouse optional |
| Scope and team cost run over | Hold each stage's exit test; sell to design partners early |
| Compliance takes longer than planned | Start controls in Stage 0, not just before the audit |
