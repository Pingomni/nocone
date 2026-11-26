# Feature comparison with the reference system

From the reference system's public documentation, and the names of its modules and pages in Community Edition 26.x. It lists what the reference system does, not how. NOCOne's code is written independently, and nothing is copied or translated from the reference system.

Status: **Yes**, **Partly** or **No**. Priority is for an operator running routers and customer links.

## Devices and ports

| Feature | NOCOne | Priority |
|---|---|---|
| Autodiscovery by CDP and LLDP, range scan | Yes | |
| Device overview, graphs, health, ports, logs, alerts sections | Yes | |
| Port page with graphs, real time, alerts and events | Yes | |
| Port page with ARP, MAC addresses and neighbours | Yes | |
| Port description parsing, customer and transit views | Yes | |
| Locations page | Yes, grouped by location text, no map | |
| Device notes | Yes | |
| Network stats: IP, TCP, UDP, ICMP, SNMP | Yes | |
| IPv6 traffic per port | Yes | |
| Separate unicast, multicast and broadcast graphs | Yes | |
| Discards, Ethernet errors, packet size, use, MACs learned per port | Yes | |
| Native VLAN and trunk per port | Yes, from Q-BRIDGE-MIB. MikroTik RouterOS doesn't report it over SNMP | |
| Port SFP readings | Partly, MikroTik only, checked on a real CCR2116 | 2 |
| MikroTik temperatures, fans and power supply readings | Yes, checked on a real CCR2116 | |
| Port filters by kind, speed, duplex and problems | Yes | |
| Deleted ports kept with their history | Yes, for 90 days, and a port that returns carries on | |
| Ping-only hosts | Yes | |
| Poller log and per-module timing | Timing yes, poller log no | 3 |
| Port type page, across devices | No | 3 |
| MAC accounting | No | 3 |
| ADSL and PAgP port details | No | 3 |

## Page by page

The reference system's device and port pages, checked against its page files, and where each is here.

| Reference system | NOCOne |
|---|---|
| Device: Overview | Overview, with information, graphs, ports, alert log, syslog, events and health |
| Device: Graphs, Health | Graphs, Health |
| Device: Ports, Basic and Details | Ports, Basic and Details |
| Device: Ports, IPv4 and IPv6 addresses, ARP, FDB, Sensors, Neighbours | Ports, the same sections |
| Device: Ports, Map, Graphs and Minigraphs | Ports, the same sections |
| Device: Ports, ADSL | No |
| Device: VLANs, Logs, Alerts | The same names |
| Device: STP, BFD, SLAs, Radios, WiFi, VMs, Routing, Pseudowires, Load Balancer | Routing and more, or Inventory |
| Device: Inventory, Printing, Windows Services | Inventory and Health. Windows services through the agent |
| Device: Ping | Graphs, System |
| Device: Netflow | Ports, Top talkers |
| Device: Saved configuration | Logs, Configuration |
| Device: Notes | Overview |
| Device tools: Connect, Device Data | Connect menu, Data |
| Device tools: Performance Data | Graphs, Polling, with the time for each table |
| Device: Packages, Processes, hrDevice | Inventory, by SNMP. Process names only, as arguments can hold passwords |
| Device: Apps | No |
| Device: Probes | Partly, service checks are a separate page |
| Device: Juniper firewall, Collectd, Munin, Show Tech-Support | No |
| Device edit: device, SNMP, delete | Edit and Delete |
| Device edit: modules | Edit, What to collect |
| Device edit: ports | Partly, alerts off for a port, from its page |
| Device edit: sensors | Edit, Sensors and limits |
| Device edit: alerts, graphs, geo, duplicates, SSH, IPMI, WMI, agent, apps | No |
| Port: Graphs, Real time, Sensors, ARP, FDB, QoS, Alerts, Alert Log, Eventlog | The same |
| Port: VLANs, Data | The same |
| Port: Create Bill | Yes |
| Port: CoS queues, ADSL, PAgP, MAC Accounting, ATM VPs | No |

## Dashboards

| Feature | NOCOne | Priority |
|---|---|---|
| Several dashboards, each private or shared | Yes | |
| Map, alert table, alert boxes, alert log, status summary, syslog, event log and graphs as widgets | Yes | |
| Traffic composition and syslog alerts widgets | No | 3 |
| Settings on each widget, an edit mode, templates, wall screen with rotation | Yes | |

## Logs

| Feature | NOCOne | Priority |
|---|---|---|
| Event log, syslog and alert log, with filters and pages | Yes | |
| ARP and MAC change events | Yes, for changes of address only | |
| Syslog listeners from settings | Yes | |

## Alerting

| Feature | NOCOne | Priority |
|---|---|---|
| Alert rules for devices, ports, entities, syslog and traps | Yes | |
| Free-form checkers: conditions typed one per line, all or any, with nested AND and OR associations | Yes, and the reference system's metric names and comparisons are accepted | |
| Compare with another metric or with @previous | Yes | |
| Sensor classes, calculated limits, warning levels and ok, warning or alert status | Yes | |
| Log an event when a sensor crosses a limit | Yes | |
| Alert delay | Yes, in seconds rather than a number of polls | |
| Checker entries, showing the state of everything a checker covers | Yes | |
| Test a checker before saving | Yes, which the reference system doesn't have | |
| Per-sensor limits and ignoring one reading | Yes, on the device's edit page | |
| Silence one alert for a while or until it clears | Yes | |
| Choose whether a checker sends recovery | Yes | |
| Checker's own channels | Yes | |
| Duplicate a checker | Yes | |
| Export and import checkers | No | 3 |
| Counter entities and BGP AFI/SAFI checkers | No | 3 |
| Syslog rules with regular expressions | Partly, text match only | 2 |
| Ignoring a whole checker or device until a time | Partly, through maintenance or turning it off | 3 |
| Scheduled maintenance, by time and group | Yes, once, daily or weekly | |
| Contacts tied to rules | Yes, channels chosen on a checker | |
| Notification transports | Partly, the common ones | 3 |

## Reports and accounting

| Feature | NOCOne | Priority |
|---|---|---|
| 95th percentile report | Yes | |
| Saved bills: 95th percentile or quota, several ports, billing day, history that keeps its terms | Yes. The reference system keeps this to its paid edition, so this is built from its form and our own design | |
| Power billing | No | 3 |

## Grouping

| Feature | NOCOne | Priority |
|---|---|---|
| Device groups | Yes, chosen by hand | |
| Groups by rule | No | 2 |
| Saved search patterns | No | 3 |
| Weathermaps and traffic maps | Partly, map colored by load | 2 |

## Collection

| Feature | NOCOne | Priority |
|---|---|---|
| Sensors, processors, memory, storage, printers | Yes | |
| BGP, OSPF, EIGRP, VRF, MPLS, BFD, SLA, wireless, VPN, STP | Yes, varying depth by vendor | |
| Custom OIDs | No | 1 |
| Static sensors and calibration | No | 2 |
| Application monitoring through the agent (web, mail, database, DNS, RADIUS and others) | No | 2 |
| Package list | Yes, by SNMP, and counts from the agent | |
| Process list | Yes, by SNMP, names only | |
| IPMI | No, needs hardware to test | 2 |
| WMI for Windows | No, needs hardware to test | 3 |
| Windows services | Partly, through the agent | 3 |
| collectd, Munin and Smokeping | No | 3 |
| RANCID | Partly, Oxidized instead | 3 |

## What NOCOne has that isn't in Community Edition

Distributed collectors with failover, SCIM, SAML, multi-tenancy, gNMI streaming, NetFlow and IPFIX top talkers, configuration diffs, ServiceNow, Jira, Splunk and Kafka.
