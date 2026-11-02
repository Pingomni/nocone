# Source analysis: Observium CE 26.1

Scanned: `~/observium-download/observium`, version `26.1.14545`, dated 2026-01-16.

The scan covered every file by count and size, and the main subsystems by structure: function
lists, configuration and decoded definition counts. It was **not** a line-by-line read of all
276,000 lines. This file records inventory facts only; see [licensing.md](licensing.md).

## Size

| Area | Files | Lines |
|---|---:|---:|
| Own PHP, excluding `libs/` and `mibs/` | | 276,480 |
| `includes/` (backend) | 837 | 145,464 |
| — `includes/discovery` | 361 | 48,267 |
| — `includes/polling` | 362 | 31,739 |
| — `includes/weathermap` | 39 | 14,951 |
| — `includes/entities` | 13 | 12,911 |
| `html/includes` (web helpers) | 735 | 68,160 |
| — `html/includes/graphs` | 636 | 29,247 |
| `html/pages` | 271 | 38,527 |
| `tests` | 50 | 13,057 |
| Bundled PHP libraries (`libs/`) | | 97,386 |
| `mibs/` | 14,004 | 896 MB on disk |

Most of the 953 MB download is MIB files. The code itself is about 60 MB, including web assets.

## Device knowledge (`definitions.dat`)

This compressed file is where much of the product's value sits. It decodes to 5.1 MB of data.

| Item | Count |
|---|---:|
| OS / device families | 797 |
| MIB definitions | 1,159 |
| Sensor definitions | 2,725 |
| Status definitions | 1,120 |
| RRD metric types | 140 |
| MAC vendor (OUI) entries | 37,925 |
| Largest OS types | network 251, power 110, wireless 57, environment 52, server 43 |

Most support is declarative, which confirms a data-driven design is the right one. There is
also vendor-specific code: 153 sensor discovery files and 104 OS polling files.

**This is the biggest cost in a rewrite.** The engine is a bounded job; matching 797 device
families is a long tail. See the coverage strategy in [TODO.md](../TODO.md).

## Subsystems

| Subsystem | Today | Scale |
|---|---|---|
| Discovery | `discovery.php`, run per device | 31 modules enabled by default |
| Polling | `poller.php`, run per device | 47 modules in the default list |
| Orchestration | `observium-wrapper` (Python 3) from cron | threads launching one PHP process per device |
| SNMP | shells out to Net-SNMP tools and parses text | 57 functions in `snmp.inc.php` |
| Time series | RRD files through `rrdtool`, optional InfluxDB | 140 types |
| Database | MySQL/MariaDB | 110 tables (108 InnoDB, 2 MEMORY); 465 SQL migrations numbered to 515 |
| Alerting | Entity checks evaluated during polling | 2,954-line core file |
| Notifications | Queue table, transports | 16: email, webhook, Telegram, ntfy, Gotify, Pushover, Signal, XMPP, Rocket.Chat, SMS and others |
| Syslog | `syslog.php` reads STDIN from the syslog daemon | rules and alerts |
| Authentication | Pluggable | 7: MySQL, LDAP, AD, RADIUS, CAS, HTTP, remote |
| Web UI | PHP pages, Bootstrap, jQuery-era JS, many libraries | 272 page files, 636 graph files |
| Agent | Unix agent plus local scripts | 66 `agent-local` entries, 38 app pollers |
| Maps | Network map, weathermap, Cytoscape | |
| Housekeeping | Cleanup jobs | 9 modules |
| Other integrations | IPMI, WMI, libvirt, RANCID, Smokeping, collectd, Munin, NfSen | |

Data domains in the schema: devices, ports, VLANs and FDB, ARP and IPs, BGP, OSPF, EIGRP, CEF, VRF,
pseudowires, sensors and status, processors, memory, storage, inventory, wireless, load balancers,
IPsec, SLA, printer supplies, VMs, packages, neighbours, alerts, logs, users.

## Community Edition gaps

- **Groups:** `includes/community.inc.php` stubs the group functions so they return empty results.
- **REST API:** no `html/api` directory in this edition.
- **Billing:** tables exist and the wrapper mentions billing, but there is no billing page in `html/pages`.
- 28 files contain checks for the edition.

## Weaknesses a rewrite can fix

| Finding | Evidence | Effect |
|---|---|---|
| External process per SNMP call | `snmp_command()`, `snmp_gen_options()`, config paths to Net-SNMP tools | High CPU overhead and text parsing fragility |
| SNMPv3 secrets in process arguments | `snmp_gen_auth()` passes `-A` and `-X` | Passwords can be visible in the process list on the poller host |
| One PHP process per device, launched by cron | `observium-wrapper`, documented cron entries | Fixed 5-minute cycle, no per-metric interval, no streaming |
| RRD files on local disk | `rrdtool.inc.php`, a pipe to `rrdtool` | Heavy disk I/O, hard to scale or make highly available, fixed resolution |
| Global `$config` and procedural code | 883 config lines in defaults; 454 files touch SQL directly | Hard to test and refactor |
| Very large single files | `common.inc.php` 5,383 lines, `functions.inc.php` 4,373 | Mixed responsibilities |
| Server-side PHP mixed with HTML, many old JS libraries | `html/pages`, `html/js` | Hard to modernise the UI |
| Syslog depends on an external daemon pipe | `syslog.php` reads STDIN | Extra deployment step |
| Limited tests | 17 PHPUnit test files, no broad device behaviour suite | Regressions are hard to detect |

These are design observations from a static scan. Nothing was run, and no performance was measured.
