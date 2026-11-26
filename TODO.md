# Do list and build plan

**Current target: enterprise product, see [docs/enterprise-plan.md](docs/enterprise-plan.md).** With a
team of 8 to 10, phases overlap: MVP at about month 10, general availability at about month 18 to 24.

Durations below are effort if 3 engineers worked through Phases 0 to 8 in order. They are rough
estimates, not commitments, so re-estimate after Phase 2.

**Rule:** own code only. Reuse ideas, never the reference system's code, schema, definitions or UI.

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

## How to read this list

Last updated 2026-11-03. Checked only against what was actually run.

- `[x]` **Done:** built and tested here, with simulators or stand-ins unless it says otherwise.
- `[~]` **Partly done:** the note says what's missing.
- `[ ]` **Not done.**
- 👤 **Needs a person or outside party.** Code can't finish it.
- 🔌 **Needs real equipment or a live service** to prove it works.

**Nothing has been tested against a real router, switch, firewall or live notification service yet.** That's the largest risk in this list.

## Next up, in order

1. 🔌 Try more real devices. A MikroTik CCR2116 works on the live site; other vendors have only been checked against published MIBs
2. 👤 Lawyer, trademark, license and business decisions in Phase 0, needed before any release
3. Read the 7-day soak result, due 2026-11-10: `python3 scripts/soak.py report .dev/soak`
4. 🔌 Try sign-in on real Active Directory and a real SAML provider
5. Create a GitHub repository, so CI and signed releases run for the first time

## Phase 0: Decisions and setup

### Legal
- [ ] 👤 Have an IP lawyer review the project, including the use of another product as a reference, and vendor logos. Needed before any release; the owner chose to start coding on 2026-11-02
- [ ] 👤 Decide the clean-room setup: who may see the source, and who writes the code
- [x] Remove the reference copy from this machine (done 2026-11-02)
- [ ] 👤 Run a trademark search on the name NOCOne (see [brand/BRAND.md](brand/BRAND.md))
- [ ] 👤 Choose the project's license

### Product decisions
- [ ] 👤 Decide on the business model: internal tool, SaaS, commercial or open source
- [ ] 👤 Pick the first 20 device families, based on devices you actually run or can get
- [ ] 👤 Decide if existing users of the reference system are a target
- [ ] 👤 Write a functional spec from public docs and product use

### Technical setup
- [x] Install Go 1.27
- [x] Create `go.mod`, the folder layout, and the Makefile
- [~] CI: written in `.github/workflows/ci.yml`, but it has never run, because no GitHub repository exists yet
- [x] Dev environment: `scripts/dev.sh` runs PostgreSQL and VictoriaMetrics without root or Docker
- [~] 🔌 Lab: the SNMP simulator works; no real or virtual devices yet
- [~] Benchmark: VictoriaMetrics measured alone. TimescaleDB can't be installed here without root, so there's no comparison
- [x] Load test: 2,000 simulated devices ([results](docs/results/load-test-2026-11-03.md))

**Exit:** not met. Needs lawyer sign-off and a CI run.

## Phase 1: Foundations

- [x] Design the PostgreSQL schema: devices, entities, credentials, jobs
- [x] Add `tenant_id` and row-level security to tenant-owned tables
- [x] Permission checks and audit log for config changes
- [x] goose migrations. sqlc was [decided against](docs/decisions/001-storage-and-messaging.md)
- [x] Config validated at startup, from a YAML file and the environment, with unknown settings refused
- [x] Structured logging, Prometheus self-metrics and OpenTelemetry traces of requests and polls, tested against a stand-in collector
- [x] System health: server errors, browser errors and crashes recorded and grouped, problem reports from users, a support file without secrets, and recordings of unsupported device models. Nothing is sent automatically; sending to PingOmni is not built
- [x] Credential encryption with a key outside the database
- [x] YAML profile schema: match rules, inheritance, metrics, states, provenance
- [x] `nocone profile lint` command
- [x] Metric naming rules, and per-device limits on entity and port series
- [x] Graceful shutdown. River was [decided against](docs/decisions/001-storage-and-messaging.md)

**Exit:** met.

## Phase 2: Polling engine

- [x] SNMP v1, v2c and v3, walk and bulk walk, tested against a real Net-SNMP agent, including wrong credentials. See [docs/testing-real-agents.md](docs/testing-real-agents.md). 🔌 Not yet tested on network equipment
- [x] Timeouts, bulk fallback and 32-bit wrap, tested with poorly behaved simulated agents
- [x] Adaptive per-device settings: bulk size is learned and remembered
- [x] Scheduler: per-data-set intervals, worker limits, and a late-poll metric
- [x] Reachability: ICMP where permitted, TCP otherwise, telling "SNMP failed" from "device down". 🔌 ICMP itself can't run on this machine
- [x] Batched writes to VictoriaMetrics, one batch per device, with retries and a size-limited disk buffer through outages
- [x] Interface collector (IF-MIB, 64-bit counters, rates)
- [x] System collector (uptime, reboot detection)
- [x] Record-and-replay test harness (`testdata/snmprec`)
- [x] Load test with simulated devices, for minutes rather than days

**Exit:** not met. The 7-day run hasn't been done, and traffic hasn't been checked against a known real source.

## Phase 3: Discovery and profiles

- [x] Device identification from sysObjectID and sysDescr
- [x] Add by IP, range scan, and neighbour-driven discovery. LLDP neighbours don't report an address yet, so that path uses CDP only
- [x] Lifecycle: new and removed hardware, state changes, and changes to a device's name, location, contact, software description and port speeds are recorded as events
- [x] Stable port IDs across reboots and ifIndex changes
- [x] Generic standard-MIB profile, with column numbers for the less common MIBs checked against the RFCs
- [x] Neighbours: LLDP and CDP
- [~] 🔌 24 families are recognised, 13 with vendor-specific data. Every vendor table and column has been checked against the vendor's published MIB (`scripts/check-profile-mibs.py`). MikroTik has run on a real CCR2116-12G-4S+, recognised correctly with 92 ports, 16 processors, memory, storage, temperature, a BGP peer and neighbours. Its inventory rows are PCI and USB devices, so they aren't useful yet. Nothing else has met real hardware
- [x] Capture tool, `nocone capture`: records a device walk and removes identifying data

**Exit:** not met. 🔌 Needs real captures.

## Phase 4: Core monitoring domains

All of these work from simulated data and hand-written recordings. 🔌 **None is verified on real devices.**

- [x] Processors
- [x] Memory pools
- [x] Storage and disk I/O
- [~] Sensors: temperature, voltage, fan, power and current. Optical power isn't in the standard MIBs, so it needs vendor profiles
- [x] Status / state sensors
- [x] Hardware inventory
- [x] IPv4 and IPv6 addresses, ARP tables
- [x] VLANs and MAC tables
- [x] Port errors, speed, duplex and stack relationships
- [x] Printer supplies
- [x] Event log for changes

**Exit:** not met. 🔌

## Phase 5: Web UI, API and alerting (MVP)

### API and access
- [x] OpenAPI spec written by hand, with a test that fails if a route and the spec disagree
- [x] API tokens, rate limits, pagination
- [x] Local login, sessions, Argon2id, CSRF, CSP, two-factor sign-in
- [x] Roles and device groups enforced in the database, plus audit log
- [~] OIDC tested against a stand-in provider, SAML against a real in-process provider. LDAP tested against real OpenLDAP over TLS. 🔌 Not tried on Active Directory (nested groups, `sAMAccountName`, `objectGUID`)

### Web UI (own original design, React + TypeScript)
- [~] Vite app, design system and embedded in the Go binary. The API client is hand-written
- [x] Layout, navigation, global search, dark mode
- [x] Overview dashboard
- [x] Device list and device detail
- [x] Port list and per-port graphs
- [x] Health pages, across devices and per device
- [x] Graphing: uPlot, time ranges, comparison, 95th percentile, CSV export
- [x] Inventory and event log pages
- [x] Device add, edit and delete. Settings page with sections for each area. Each tenant's administrators can change organization name, default poll interval, idle timeout, required two-factor sign-in and history kept, all enforced by the server. Installation-wide settings are shown there, and changed in the configuration file
- [x] Customisable personal dashboards
- [x] Charts: uPlot for every time series, ECharts for alert history, port use, flow diagrams and downtime, Cytoscape for the network map, and react-grid-layout for My dashboard. ECharts downloads only on pages that use it
- [x] Navigation grouped into menus, with a phone layout, and a device page with its own sections, health summary, port state and activity log
- [x] Device sections: each measure across 6 hours, a day, a week and a month with now, average and maximum. Ports with basic and detail views, small graphs, state filters and search, plus IP addresses, ARP, FDB, neighbours and VLANs. A year's view needs longer retention than the default 30 days
- [x] Each port has its own page with traffic, packets and errors over four periods, a real-time view read straight from the device, and its alerts and events. Real-time readings are shared and taken at most about once a second
- [x] Connections page from port descriptions (customers, transit, peering, core, servers), Locations page, device notes, network stats graphs, and each port's addresses, ARP, MAC addresses and neighbours. The rest of the comparison with the reference system is in [docs/feature-gap.md](docs/feature-gap.md)
- [x] Ports that go from a device are kept for 90 days, with their graphs, and a port returning under its name carries on with its history. Ping-only hosts for equipment without SNMP
- [x] Scheduled maintenance windows for a device, a group or everything, once, daily or weekly
- [x] Event log, syslog and alert log with search, filters, dates and pages, across all devices and on each device. Events for an address changing MAC. Syslog listeners turned on and moved from Settings without a restart, with what to keep and for how long. Icons from Lucide on every menu and tab
- [x] Full port detail: unicast, multicast and broadcast, discards, Ethernet errors including MikroTik's table, IPv6 traffic, packet size, use, native VLAN and trunk, MACs learned, SFP readings on MikroTik, QoS and stack on the port page, and port list filters. ADSL, MAC accounting, PAgP and Juniper or Nokia queues aren't built
- [x] Device and port pages compared with the reference system's, page by page in docs/feature-gap.md: port VLANs and Data, device Data, Connect, Syslog on the overview, IPv4 and IPv6 lists, port Sensors, Map, Graphs and Minigraphs, processes, hardware and installed software, time by table, What to collect, and alerts off per port
- [x] Custom alert checkers: conditions on any value of devices, ports and collected items, all or any, associations by device, group and item, a test before saving, an entries page, reading limits, silencing one alert, per-checker recovery and channels
- [x] Sensors as the reference system has them: class, calculated limits from the first reading, warning levels, status and events. Checker conditions typed one per line with every comparison the reference system has, its metric names and @previous, nested association rules, and an alert list with types and status filter
- [x] Traffic accounting: bills by 95th percentile or quota, with their own permanent five-minute samples, finished periods frozen with their terms, CSV, and a Create bill link on each port
- [x] Dashboards: several per person, private or shared, 24 kinds of configurable widget, an edit mode, templates and a full-screen wall mode that rotates
- [~] Vendor logos kept in the app for 17 brands, shown on the device page, device list and device support page. Arista, Aruba, Extreme, HPE, Microsoft and APC have none, so they show an initial. 👤 Needs the lawyer's view before release

### Alerting
- [~] State machine done, with 11 fixed rule kinds. Free-form `expr` rules were [decided against for now](docs/decisions/001-storage-and-messaging.md)
- [x] Rule editor with preview
- [x] Default rule set
- [x] Maintenance windows, acknowledgements, dependency suppression, escalation
- [x] Notifications with retry: email, webhook, Telegram, Slack, Teams, ntfy, PagerDuty. 🔌 Tested with local stand-ins only, and Teams only as a Slack-format webhook
- [x] Templates for notification messages

### Release
- [~] `.deb` installed and running in production at noc.pingomni.com with `deploy/install-public.sh`, behind nginx with a Let's Encrypt certificate. RPM, container and Compose files are written but have never run
- [x] Install and upgrade docs
- [x] Backup and restore, tested by restoring and signing in to the copy. Graph history restore isn't tested
- [ ] 👤🔌 Pilot on a real network

**Exit:** not met. Needs the pilot.

## Phase 6: Routing, L2 and advanced domains

🔌 **None of these is verified on real devices.**

- [~] BGP peers, from the standard MIB. No address families or vendor MIBs
- [x] OSPF neighbours and interfaces
- [~] EIGRP, columns checked against CISCO-EIGRP-MIB. 🔌 Not tried on a real router
- [x] VRF
- [~] CEF: forwarding prefix counts only, no drop or exception stats
- [~] Pseudowires, BFD and MPLS tunnels, from RFC MIBs. Plain LDP LSPs aren't built
- [x] Spanning tree
- [~] QoS: Cisco CBQoS classes with port, direction, byte totals and bit rates before and after policy. No police or queue stats, and no other vendors
- [~] VPN: Cisco IKE and IPsec, FortiGate IPsec, Cisco remote access and GlobalProtect counts. No other vendors
- [~] Wireless: MikroTik and Ubiquiti radios and links, UniFi radios, Cisco and Aruba access points. Per-client data only from MikroTik
- [~] Point-to-point radios: Ubiquiti airMAX and MikroTik signal, rates and quality. No licensed-band radio vendors
- [~] Load balancers: F5 virtual servers, pools and members, and Citrix ADC virtual servers, with traffic rates for virtual servers. No traffic counters for pools or members
- [x] SLA probes: standard ping MIB and Cisco IP SLA
- [~] Virtual machines: VMware only
- [x] Topology map (Cytoscape) with live link load

**Exit:** not met. 🔌

## Phase 7: Syslog, traps, agent and integrations

- [x] Syslog listener: UDP, TCP and TLS, RFC 3164 and 5424. TLS listening is written, but only plain TCP was exercised
- [x] Syslog storage with daily partitions and retention, search UI, rules and alerts
- [~] SNMP traps: v1, v2c and v3, with alerts, only from known devices using their own credentials, with 1,320 names from published MIBs. v3 replays are refused, tested by resending captured signed messages. No uploading of other MIBs
- [~] Go agent, using a token over HTTPS rather than mTLS. Run for real on Linux. FreeBSD and Windows builds compile, and their parsers are tested on sample output, but they've never run on those systems
- [~] Agent modules: memory, load, disks, services and package counts. A failed service raises an alert. No per-package list or application checks
- [~] Service checks: HTTP, TCP, DNS and TLS expiry. No Nagios plugins, because running local commands needs a security design first
- [ ] 🔌 IPMI and Windows monitoring
- [x] Traffic billing report (95th percentile)
- [~] 🔌 gNMI streaming: subscriptions over real gRPC against a stand-in target, with failover between servers by database lock. Set up, status, latest values and graphs are on the device page, checked in a browser. Never tried on a real router
- [~] Flow collection: NetFlow v5 and v9 and IPFIX, tested with softflowd, a real exporter, with top talkers per device and across all devices kept for 7 days. 🔌 Not tried with a router's exporter. No ASNs or application names, and no sampling option report
- [~] Prometheus endpoint, and a bundled Grafana dashboard whose queries were checked against VictoriaMetrics. The dashboard has never been loaded into Grafana itself
- [~] Config backup: administrators can read a device's configuration from Oxidized, with each view audited. Every distinct version is checked hourly and kept encrypted, the last 50 per device, with line-by-line changes and a device event on each change. Tested against a stand-in, never a real Oxidized
- [~] Outgoing webhooks, and `nocone netbox sync` adds active NetBox devices, tested against a stand-in. It's one-way, adds only, and uses one SNMP community for everything it adds

**Exit:** not met.

## Phase 8: Scale, HA and v1.0

- [x] Remote collectors over HTTPS: site assignment, shared work with failover, disk buffer through outages, ordered replay, offline alert. Tested with real collector processes and simulators. Not yet tested across a real WAN or a long outage
- [x] Failover among pollers works by row claims, tested by killing an instance. See [results](docs/results/failure-test-2026-11-03.md)
- [~] Results are claimed once, and rate state survives renumbering. No message redelivery exists yet
- [~] Stateless API, and one alert evaluator at a time. Failover to a real PostgreSQL replica tested on one machine, with polling back 0.4 s after promotion. Nothing promotes a replica automatically
- [~] VictoriaMetrics retention is a setting. No downsampling or cluster guidance
- [x] Retention and housekeeping jobs
- [ ] Load test at 20,000 simulated devices: this machine can't simulate that many
- [ ] 👤 External security audit and penetration test
- [~] SBOM generated. Signed releases are written in `release.yml`, but have never run
- [ ] 👤 Importer for the reference system's data, only if counsel approves
- [x] User, admin and profile-author documentation
- [x] Upgrades: an automated test (`scripts/failure-test.py`) runs an older version on the new schema, then replaces it

**Exit:** not met.

## Phase 9: Enterprise features and compliance

### Identity and tenancy
- [~] Tenant admin page where platform administrators create, list, suspend, resume and delete tenants. Suspending blocks sign-in, API tokens and collectors, and stops polling, checks, streams, alerts, notifications and reports; deleting also removes the tenant's graphs. Tenants, device groups and collector sites exist, but aren't one hierarchy
- [~] MFA and SAML done. SCIM provisions users and groups, and a group named like a device group gives its members access, without ever widening access when someone leaves. Neither tried with Entra ID, Okta or another real provider
- [x] Custom roles with per-action permissions, alongside the three fixed roles and per-group device access. Tested against privilege escalation and across tenants

### Reliability and operations
- [~] Failure tests: instance killed, database lost and restarted, failover to a replica, metric store lost, site link lost for a collector, all on one machine. No real network partition
- [~] Rolling upgrade tested across one version step, with no polling gap. No load balancer was in the test, so a request to the instance being replaced still fails
- [~] Helm chart written, but never deployed. An air-gapped bundle is built by `scripts/build-airgap.sh`, without its own copies of PostgreSQL and VictoriaMetrics
- [~] Disaster recovery drill: both databases and the key file removed, rebuilt from a backup, with polling back in 7.9 s. Graph history wasn't part of it, and it was on one machine
- [~] Log store: the packages carry VictoriaLogs, run as the `nocone-logs` service, and syslog is kept there; PostgreSQL holds only what detection and alert rules read, and existing messages are copied over once. Tested against a real VictoriaLogs 1.54 for storing, searching, tenants, device groups, the copy, deleting a tenant and an outage. 🔌 Never run at volume. Traps and flows are still in PostgreSQL, and `scripts/backup.sh` doesn't include the store
- [~] Runbook and proposed service levels written. No LTS or support process, which are 👤 business decisions

### Security and compliance
- [~] The encryption key can come from HashiCorp Vault or OpenBao, read at startup, tested against a stand-in. No cloud KMS, no key rotation without a restart, and device credentials still live in PostgreSQL, encrypted
- [~] FIPS build documented, but not validated. Argon2id would need replacing for strict compliance
- [x] Audit log export for SIEMs, as JSON lines that can resume
- [ ] 👤 SOC 2 and ISO 27001 controls and readiness assessment

### Product
- [x] Availability, capacity and billing reports with CSV, print-to-PDF and scheduled email
- [~] Capacity forecast, a straight-line estimate, and alerts on unusual port traffic. Once an hour of the week has about two weeks of history, a port is compared with that hour, so regular busy periods don't raise alerts. Hours are UTC, so a daylight saving change shifts them by one hour until they relearn
- [~] PagerDuty, Slack, Splunk, ServiceNow, Jira and Kafka. Only Kafka tested against a real protocol (an in-process broker), the others against stand-ins. Jira adds a comment when resolved rather than closing the issue, because workflows differ

**Exit:** not met.

## Ongoing: Device coverage

- [ ] 👤 Rank families by demand
- [x] Unknown devices fall back to the generic profile
- [~] Goal of 50 families at MVP: 24 recognised so far, 13 with vendor data
- [x] Capture tool, so users can submit sanitised recordings
- [x] Guide for profile authors ([docs/profile-guide.md](docs/profile-guide.md)). Accepting contributions is 👤 a decision
- [~] Device support page in the app. Not published publicly
- [~] Every profile lists its provenance. Only 2 have recorded tests, and both recordings are hand-written

## Main risks

| Risk | Impact | Response |
|---|---|---|
| Copyright claim | Could stop distribution | Clean-room process and lawyer review before coding |
| Device coverage takes far longer than the engine | Product looks incomplete | Generic fallback, focus on demand, community profiles |
| Odd device behaviour that only real hardware shows | Wrong data, poll failures | Lab, recordings, pilot sites |
| Time series choice is wrong for the workload | Costly change | Phase 0 benchmark; hide storage behind an interface |
| MIB parser library is stale | Tooling gaps | Dev-time use only; replace or fork if needed |
| Scope is too large for the team | Never ships | Hold the MVP boundary; move other domains to later phases |
