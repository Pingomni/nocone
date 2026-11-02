# Target architecture

> **Superseded in part.** [enterprise-plan.md](enterprise-plan.md) wins where they differ: React
> replaces templ + htmx, NATS JetStream connects remote collectors, and ClickHouse holds logs and
> flows at larger sites.

## Why Go fits

Your choice of Go holds up. The core of this system is thousands of concurrent, network-bound
device conversations, which goroutines handle well. Native SNMP removes the process-per-call
cost, and a single static binary makes remote pollers easy to deploy. The web UI gains least
from Go, so the UI design below keeps it simple.

## Overview

```
 Devices ── SNMP / gNMI / ICMP / agent ──► Poller workers ──┐
    │                                          ▲            ├─► VictoriaMetrics (time series)
    └── syslog / SNMP traps ──► Listeners ─────┼───────────►│
                                               │            └─► PostgreSQL (inventory, state, alerts)
                                         Scheduler                     │
                                               ▲                       ▼
 Browser ◄── Web UI (templ + htmx + uPlot) ◄── REST API ◄──── Alert engine ──► Notifications
```

One binary, `netmon`, with roles: `netmon server`, `netmon poller`, `netmon migrate`,
`netmon profile lint`. All roles can run in one process for a small install.

## Package layout

```
cmd/netmon/            entry point and role selection
internal/snmp/         gosnmp wrapper: sessions, rate limits, retries, v3 secrets
internal/collect/      collector interface and per-domain collectors
internal/discovery/    device identification, entity discovery, topology
internal/profile/      YAML profile loading, validation, matching
internal/scheduler/    per-device and per-metric timing, sharding
internal/metrics/      batching writer and query client for VictoriaMetrics
internal/store/        sqlc queries on PostgreSQL
internal/alert/        rules, state machine, maintenance windows
internal/notify/       notification channels
internal/ingest/       syslog and trap listeners
internal/auth/         sessions, RBAC, OIDC, LDAP, RADIUS
internal/api/          REST API from an OpenAPI spec
internal/web/          templ pages and static assets
profiles/              device profiles (YAML)
migrations/            goose migrations, newly designed
testdata/snmprec/      recorded device responses
```

## Key designs

### Device profiles

A profile is YAML that says how to recognise a device family and what to collect. Profiles support
inheritance so a vendor's common items are shared. Each one records its sources. Go code is only
used for what YAML can't express, behind a small plugin interface.

`netmon profile lint` validates each profile against its MIB and its recorded responses.

### Polling

- Goroutine worker pool with a global limit and a limit per device.
- Each metric group has its own interval, such as interface counters every 60 s and inventory hourly.
- Polls are spread across the interval so they don't all start together.
- Adaptive per-device settings: bulk size, timeout, back-off when a device is slow.
- `context` deadlines on all work, so one bad device cannot hold up others.

### Remote pollers

Pollers connect to the server over mTLS gRPC, get work assignments and return data. They buffer
on disk when the link is down. NATS JetStream is only added if the benchmarks show gRPC is not
enough, because every extra service is a cost for small installs.

### Storage

- **PostgreSQL:** devices, ports, sensors, topology, alert state, users, logs.
- **VictoriaMetrics:** all numeric samples, labelled with device, entity and metric. Replaces RRD and
  gives PromQL-style queries, retention control and downsampling.
- **Syslog:** PostgreSQL partitions first. Move to ClickHouse or VictoriaLogs only if volume demands it.

Metric labels must avoid unbounded values to keep cardinality under control. Port IDs are stable
identifiers; interface descriptions stay in PostgreSQL.

### Alerting

Rules are stored in the database and written with `expr` expressions. An explicit state machine
covers OK, pending, firing, acknowledged and suppressed. Evaluation runs separately from polling and
reads recent samples. Rules can also evaluate over time windows. Dependencies suppress child alerts
when a parent router is down.

### Security

- SNMP secrets never appear in process arguments, because there are no subprocesses.
- Device credentials are encrypted at rest with a key held outside the database.
- RBAC per device group, plus an audit log.
- Argon2id for local passwords, CSRF protection, strict CSP, OIDC and optional MFA.

### Improvements over the current system

| Area | Today | New |
|---|---|---|
| Polling interval | 5-minute cycle | Per-metric, down to 60 s or better |
| SNMP | Spawns Net-SNMP processes | Native, in-process |
| Telemetry | SNMP pull | SNMP plus gNMI streaming |
| Traps | No `snmptrap` handling found in the PHP code | Built-in listener |
| Syslog | External pipe | Built-in listener (RFC 3164 and 5424) |
| Metrics store | RRD files | VictoriaMetrics |
| API | None in CE | Full OpenAPI REST API |
| Groups / RBAC | Stubbed in CE | Core feature |
| Scale-out | Partitioned pollers by `poller_id`, using the shared database | Remote pollers over mTLS with disk buffering |
| Flow data | NfSen integration | Optional NetFlow/sFlow/IPFIX collector |
| Install | PHP, Apache, MySQL, Python, rrdtool, Net-SNMP, cron | One binary plus PostgreSQL and VictoriaMetrics |
| Self-monitoring | Poller log page and wrapper stats | Prometheus metrics and OpenTelemetry traces |

## Performance targets

These are goals to prove in Phase 2 and Phase 8, not measurements.

| Target | Value |
|---|---|
| Single node | 2,000 devices and 100,000 ports at 60 s interface polling |
| With remote pollers | 20,000 devices |
| Average poll of a 48-port switch | Under 2 s |
| UI page load, 95th percentile | Under 300 ms |
| Graph query for one month of data | Under 500 ms |
