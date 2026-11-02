# Do list and build plan

**Current target: enterprise product, see [docs/enterprise-plan.md](docs/enterprise-plan.md).** With a
team of 8 to 10, phases overlap: MVP at about month 10, general availability at about month 18 to 24.

Durations below are effort if 3 engineers worked through Phases 0 to 8 in order. They are rough
estimates, not commitments, so re-estimate after Phase 2.

**Rule:** own code only. Reuse ideas, never Observium's code, schema, definitions or UI.

| Phase | Goal | Estimate |
|---|---|---|
| 0 | Legal, decisions, benchmark, repo setup | 3–4 weeks |
| 1 | Foundations: data model, config, profile format | 4–6 weeks |
| 2 | Polling engine: one device, end to end | 6–8 weeks |
| 3 | Discovery and profiles | 6–8 weeks |
| 4 | Core monitoring domains | 8–10 weeks |
| 5 | Web UI, API, alerting → **MVP** | 10–12 weeks |
| 6 | Routing, L2 and advanced domains | 8–10 weeks |
| 7 | Syslog, traps, agent, integrations | 6–8 weeks |
| 8 | Scale-out, HA, hardening → **v1.0** | 8–10 weeks |
| 9 | Enterprise features and compliance → **GA** | Not sized yet; runs alongside Phases 5–8 |
| Ongoing | Device coverage | Never finished |

## Progress

Last updated 2026-11-02. The first working path is built: a device is polled, its data is stored, and it appears on live pages.

### Built and tested
- [x] Sign-in screen, in light and dark, matching RadiusOne and DNSOne
- [x] Argon2id passwords, hashed session tokens, HttpOnly SameSite cookies, sign-out
- [x] Lockout after repeated failures, with no hint about which usernames exist
- [x] Cross-site request blocking, CSP and security headers
- [x] Audit log that can't be edited or deleted through the app's database access
- [x] Tenants with row-level security on all tenant-owned tables
- [x] Viewer, operator and admin roles (viewers can't change devices)
- [x] Add a device with a live connection test; delete a device; poll on demand
- [x] Device credentials encrypted with a key outside the database, never returned by the API
- [x] Poll scheduler with a per-device interval and a worker limit
- [x] System and interface collection, with 64-bit counters, wrap and reboot handling, plus CPU
- [x] Metrics written to and read from VictoriaMetrics
- [x] Device up/down, restart and port up/down events
- [x] Overview, device list, add device and device detail pages, with live uPlot graphs
- [x] SNMP v2c simulator, `nocone-sim`, for development and tests
- [x] Two-factor sign-in with an authenticator app and one-time recovery codes
- [x] Change password; accounts with a temporary password must replace it first
- [x] User management for administrators, with protection for the last administrator
- [x] Audit log page
- [x] Edit a device, keeping or replacing its credentials
- [x] Alert rules, with default rules for each new tenant, and a wait before alerting
- [x] Active alerts, history, acknowledging, and device maintenance windows
- [x] Notifications by email, webhook, Slack or Teams webhook, and Telegram, with retries and a test button
- [x] Traffic graph for each port

### Written but not proven
- [ ] Test SNMP v3 against a real agent; the simulator only speaks v2c
- [ ] Test against real routers and switches; so far only the simulator has been polled
- [ ] Send a real email, Slack, Teams and Telegram message; tests used local stand-ins for these

### Next up, in order
- [ ] Keep port history when ifIndex changes after a reboot
- [ ] Reachability checks with ping, so "SNMP failed" and "device down" are told apart
- [ ] Edit notification channels (today: delete and add again) and alert escalation
- [ ] Alert dependencies, so a dead router suppresses alerts from devices behind it
- [ ] Discovery of neighbours (LLDP, CDP) and the network map
- [ ] Faster collection: request several table columns together instead of 14 separate walks
- [ ] Device profiles (YAML) and health sensors
- [ ] CI: build, tests, lint, govulncheck and license checks
- [ ] HTTPS setup and an install package
- [ ] Decide on sqlc; SQL is hand-written with pgx so far
- [ ] Trust a configured proxy for client addresses, so lockout works behind a load balancer

## Phase 0: Decisions and setup

### Legal (needed before any release; the owner chose to start coding on 2026-11-02)
- [ ] Have an IP lawyer review [docs/licensing.md](docs/licensing.md) and answer its questions
- [ ] Decide the clean-room setup: who may see the source, and who writes the code
- [ ] Remove the reference copy from implementer machines
- [ ] Run a trademark search on the name NOCOne (see [brand/BRAND.md](brand/BRAND.md))
- [ ] Choose the project's license

### Product decisions
- [ ] Decide on the business model: internal tool, SaaS, commercial or open source
- [ ] Pick the first 20 device families, based on devices you actually run or can get
- [ ] Decide if existing Observium users are a target; if so, plan the importer (Phase 8)
- [ ] Write a functional spec from public docs and product use

### Technical setup
- [x] Install Go 1.27
- [x] Create `go.mod`, the folder layout, and the Makefile
- [ ] CI: build, tests, golangci-lint, govulncheck, license check on dependencies
- [x] Dev environment: `scripts/dev.sh` runs PostgreSQL and VictoriaMetrics without root or Docker
- [ ] Set up a lab: SNMP simulator plus a few real or virtual devices
- [ ] Benchmark VictoriaMetrics vs TimescaleDB on simulated data for 100,000 ports. Decide and record the result
- [ ] Benchmark gosnmp against 500 simulated devices

**Exit:** lawyer sign-off, storage decision recorded, CI green on an empty project.

## Phase 1: Foundations

- [ ] Design the PostgreSQL schema from the spec: devices, entities, credentials, jobs
- [x] Add `tenant_id` and row-level security to tenant-owned tables from the first migration
- [ ] Central permission check and audit log for all config changes
- [ ] goose migrations and sqlc queries
- [ ] Config system: file plus environment, validated at startup
- [ ] Structured logging, Prometheus self-metrics, OpenTelemetry tracing
- [ ] Credential encryption with a key outside the database
- [ ] Define the YAML profile schema: match rules, inheritance, metrics, states, provenance
- [ ] `netmon profile lint` command
- [ ] Metric naming and label rules, with a cardinality guard
- [ ] River job setup and graceful shutdown

**Exit:** a device can be added by CLI with encrypted credentials; a sample profile passes lint.

## Phase 2: Polling engine

- [ ] SNMP wrapper: v1, v2c, v3 (with modern SHA-2 and AES), walk and bulk walk
- [ ] Handle bad device behaviour: timeouts, non-increasing OIDs, bulk fallback, 32-bit counter wrap
- [ ] Adaptive per-device settings
- [ ] Scheduler: per-group intervals, spreading, limits, missed-poll tracking
- [ ] Reachability checks with pro-bing, and device up/down state
- [ ] Batching writer to VictoriaMetrics with retries
- [ ] Interface collector (IF-MIB, 64-bit counters, rates)
- [ ] System collector (uptime, reboot detection)
- [ ] Record-and-replay test harness (`testdata/snmprec`)
- [ ] Load test with simulated devices, against the [targets](docs/architecture.md#performance-targets)

**Exit:** 500 simulated devices polled for 7 days with no leaks or missed cycles; traffic correct against a known source.

## Phase 3: Discovery and profiles

- [ ] Device identification from sysObjectID and sysDescr
- [ ] Add by IP, range scan, and neighbour-driven auto-discovery
- [ ] Entity lifecycle: new, changed, gone, and history
- [ ] Stable entity IDs across reboots and ifIndex changes
- [ ] Generic standard-MIB profile: IF-MIB, ENTITY-MIB, ENTITY-SENSOR-MIB, HOST-RESOURCES-MIB, UCD-SNMP-MIB
- [ ] Neighbours: LLDP, CDP
- [ ] Write profiles for the first 20 families, from vendor MIBs and captures
- [ ] Capture tool: record a sanitised device walk, removing secrets and identifying data

**Exit:** the 20 families are auto-identified and collected, with tests passing from recordings.

## Phase 4: Core monitoring domains

- [ ] Processors
- [ ] Memory pools
- [ ] Storage and disk I/O
- [ ] Sensors: temperature, voltage, fan, power, current, optical power
- [ ] Status / state sensors
- [ ] Hardware inventory
- [ ] IPv4 and IPv6 addresses, ARP / neighbour tables
- [ ] VLANs and FDB (MAC tables)
- [ ] Port errors, duplex, speed, and stack relationships
- [ ] Printer supplies
- [ ] Event log for changes

**Exit:** every domain has tests from recordings and is verified on real lab devices.

## Phase 5: Web UI, API and alerting (MVP)

### API and access
- [ ] OpenAPI spec and generated server
- [ ] API tokens, rate limits, pagination
- [x] Local login, sessions, Argon2id, CSRF, CSP
- [ ] RBAC with device groups, plus audit log
- [ ] OIDC and LDAP / AD

### Web UI (own original design, React + TypeScript)
- [ ] Vite app, generated API client, design system, embed in the Go binary
- [ ] Layout, navigation, global search, dark mode
- [ ] Overview dashboard
- [ ] Device list and device detail
- [ ] Port list and port detail
- [ ] Health pages for each domain
- [ ] Graphing: uPlot, time ranges, comparison, 95th percentile, export
- [ ] Inventory and event log pages
- [ ] Device add, edit and delete, settings pages
- [ ] Customisable dashboards

### Alerting
- [ ] Rule engine with `expr` and a state machine
- [ ] Rule editor with test / preview
- [ ] Default rule set
- [ ] Maintenance windows, acknowledgements, dependency suppression
- [ ] Notifications with retry: email, webhook, Telegram, Slack, Teams, ntfy, PagerDuty
- [ ] Templates for notification messages

### Release
- [ ] Packages: deb, rpm, container, Compose file
- [ ] Install and upgrade docs
- [ ] Backup and restore procedure
- [ ] Pilot on a real network

**Exit:** a pilot site runs it for 30 days and relies on it in place of its existing monitoring.

## Phase 6: Routing, L2 and advanced domains

- [ ] BGP peers, including address families and vendor MIBs
- [ ] OSPF
- [ ] EIGRP
- [ ] VRF
- [ ] CEF and forwarding stats
- [ ] Pseudowires, MPLS LSPs, BFD
- [ ] Spanning tree
- [ ] QoS (CBQoS and equivalents)
- [ ] IPsec tunnels and remote access VPN
- [ ] Wireless: controllers, APs, clients
- [ ] Point-to-point radios
- [ ] Load balancers
- [ ] IP SLA
- [ ] Virtual machines
- [ ] Topology map (Cytoscape) and traffic weathermap

**Exit:** each domain is checked against a lab or real device.

## Phase 7: Syslog, traps, agent and integrations

- [ ] Syslog listener: UDP, TCP, TLS, RFC 3164 and 5424
- [ ] Syslog storage with partitions and retention, search UI, rules and alerts
- [ ] SNMP trap listener with v3 support, MIB name lookup, trap alerts
- [ ] New Go agent for Linux, BSD and Windows, with mTLS
- [ ] Agent modules: disks, packages, services, and common apps (Nginx, MySQL, PostgreSQL, Redis)
- [ ] Service checks: HTTP, TCP, DNS, TLS expiry, and Nagios-plugin compatibility
- [ ] IPMI and Windows monitoring (WinRM rather than WMI where possible)
- [ ] Traffic billing (a gap in CE)
- [ ] gNMI streaming for supported vendors
- [ ] Optional flow collection with goflow2
- [ ] Prometheus metrics endpoint and Grafana data source
- [ ] Config backup integration (RANCID, Oxidized)
- [ ] Outgoing webhooks and a NetBox sync

**Exit:** each listener survives a sustained load test, and the agent is deployable on all target OSes.

## Phase 8: Scale, HA and v1.0

- [ ] Remote collectors: NATS leaf nodes, mTLS, work assignment, vmagent disk buffering
- [ ] Collector failover and rebalancing
- [ ] Idempotent result processing
- [ ] Server HA: stateless web and API, leader election, PostgreSQL replication
- [ ] VictoriaMetrics retention, downsampling, cluster guidance
- [ ] Retention and housekeeping jobs
- [ ] Load test at 20,000 simulated devices
- [ ] External security audit and penetration test
- [ ] SBOM and signed releases
- [ ] Observium data importer, only if counsel approves
- [ ] Complete user, admin and profile-author documentation
- [ ] Upgrade tests between versions

**Exit:** performance targets met, audit findings fixed, v1.0 released.

## Phase 9: Enterprise features and compliance

### Identity and tenancy
- [ ] Organisation → site → device group hierarchy, tenant admin UI
- [ ] SAML, SCIM provisioning, MFA
- [ ] Custom roles with per-group and per-action permissions

### Reliability and operations
- [ ] Failure tests: node loss, site link loss, database failover
- [ ] Zero-downtime upgrades, with rolling upgrade tests
- [ ] Helm chart, air-gapped install bundle
- [ ] Backup, restore and disaster recovery drills
- [ ] ClickHouse pipeline for syslog, traps, flows
- [ ] Published SLOs, runbooks, LTS and support process

### Security and compliance
- [ ] External secret stores and KMS
- [ ] FIPS 140-3 build mode
- [ ] Immutable audit log export to SIEM
- [ ] SOC 2 and ISO 27001 controls and readiness assessment

### Product
- [ ] SLA and availability reports, scheduled PDF and CSV exports
- [ ] Capacity forecasts and baseline-based anomaly alerts
- [ ] ServiceNow, Jira, PagerDuty, Slack, Teams, Splunk and Kafka integrations

**Exit:** 50,000 simulated devices meet targets, failure tests pass, three design partners run it in production.

## Ongoing: Device coverage

Coverage is the real long-term cost, because the reference system recognises 797 device families.

- [ ] Rank families by demand; don't attempt all 797
- [ ] Standard MIBs give baseline data on many devices, so always fall back to the generic profile
- [ ] Goal: 50 families at MVP, 150 at v1.0, then by demand (targets to review)
- [ ] Provide the capture tool, so users can submit sanitised recordings
- [ ] Publish a guide for profile authors and accept community contributions
- [ ] Publish a public coverage table showing what each family supports
- [ ] Every profile lists its provenance and has a recorded test

## Main risks

| Risk | Impact | Response |
|---|---|---|
| Copyright claim | Could stop distribution | Clean-room process and lawyer review before coding |
| Device coverage takes far longer than the engine | Product looks incomplete | Generic fallback, focus on demand, community profiles |
| Odd device behaviour that only real hardware shows | Wrong data, poll failures | Lab, recordings, pilot sites |
| Time series choice is wrong for the workload | Costly change | Phase 0 benchmark; hide storage behind an interface |
| MIB parser library is stale | Tooling gaps | Dev-time use only; replace or fork if needed |
| Scope is too large for the team | Never ships | Hold the MVP boundary; move other domains to later phases |
