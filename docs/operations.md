# Runbook

| Symptom | Check first | Likely cause and fix |
|---|---|---|
| Sign-in shows "unavailable" | `/readyz` | PostgreSQL is down or unreachable. Start it, and the server recovers without a restart. |
| Graphs say "Metrics are unavailable" | VictoriaMetrics `/health` | VictoriaMetrics is down. Polling continues, but samples from that time are lost. |
| Device shows "SNMP not answering" | Test SNMP from the server | Credentials changed, an ACL blocks the server, or SNMP is off on the device. |
| Device shows "Down" | Ping from the server | Device or path is down. Note that without `CAP_NET_RAW`, this relies on TCP probes. |
| `nocone_polls_late` rising | Server CPU and `nocone_devices` | Too many devices for one poller. Add another instance with `NOCONE_ROLES=poller`. |
| `nocone_notifications_failed` above 0 | Alerts → Notifications | A channel has run out of retries. Its last error is shown there. |
| Syslog not appearing | Source address vs device address | Only addresses of known devices are accepted. The source must match the device's address in NOCOne. |
| Stored credentials can't be read | `NOCONE_SECRET_KEY_FILE` | The key changed or was lost. Restore it from backup, or re-enter credentials on each device. |

## Flows

Set `NOCONE_FLOW_LISTEN=:2055` and send NetFlow v5 or v9, or IPFIX, from a device NOCOne monitors, using its monitored address as the source. **Top talkers** then appears on its page.

- Each device keeps its top 100 conversations per minute, with the rest added up, for 7 days. That's at most about 1 million rows per device, so plan database space if many devices export.
- Flow packets aren't authenticated, so anyone who can reach the port can pretend to be a known device. Allow it only from your network equipment.

## Streaming telemetry (gNMI)

Set up one device at a time, as an administrator:

```bash
curl -X PUT https://nocone.example.com/api/v1/devices/DEVICE_ID/gnmi -H "Authorization: Bearer $TOKEN" \
  -d '{"address":"router1:9339","username":"telemetry","password":"...","paths":["/interfaces/interface/state/counters"]}'
```

Values are stored as `nocone_gnmi_value{device,path}`, up to 5,000 per device, for use in Grafana. Only numbers are kept. `GET` the same address to see whether it's streaming.

Devices' certificates are checked against `NOCONE_GNMI_CA_FILE`. If a device has a self-signed certificate that you can't check, `NOCONE_GNMI_SKIP_VERIFY=true` encrypts the link without proving who's at the other end, so its password could be taken by someone able to intercept it.

## Remote collectors

Use one at a site the server can't reach directly. It needs an outbound HTTPS connection to the server, and SNMP access to its devices. It doesn't need the database.

1. In **Collectors**, add one and copy its token, which is only shown once. Add a second with the same site name for failover.
2. On the collector machine, put `NOCONE_COLLECTOR_TOKEN` and `NOCONE_SERVER_URL` in `/etc/nocone/collector.env` with mode 600, and start `deploy/systemd/nocone-collector.service`.
3. Set **Remote site** on each device. Its first poll is the test, so check that it comes up.

What to expect:

- **Server unreachable:** the collector keeps polling the devices it already knows and saves results to its spool directory. It sends them oldest first when the link returns, and graphs fill in. Up to 20,000 batches are kept, and the oldest go first beyond that.
- **Collector restarted during an outage:** the device list is only held in memory, so it can't poll until the server returns. Its saved results are still sent.
- **Collector dead:** other collectors at the site take over within a poll interval. With none left, its devices stop updating, and the **Collector offline** alert fires after about four minutes.
- **Security:** a collector receives the SNMP credentials of its site's devices, and they're never written to disk. Treat its token like a password. Deleting the collector revokes it.

## Service levels

These are proposed targets, not measured or promised:

| Measure | Target |
|---|---|
| Web UI availability | 99.9% monthly |
| Polls completed on time | 99% |
| Alert raised after a failure | Within 2 minutes |
| Notification sent after an alert | Within 30 seconds |

## Watching a Linux server's services over SNMP

NOCOne reads a server's systemd services through Net-SNMP, with a small read-only script the
package installs at `/usr/share/nocone/snmp/nocone-service-states`. On the server:

1. Install the agent: `apt install snmpd`.
2. Copy the script to the server, for example to `/usr/local/lib/nocone/nocone-service-states`, and
   add to `/etc/snmp/snmpd.conf`:

   ```
   extend nocone-services /usr/local/lib/nocone/nocone-service-states
   ```

   Keep the agent's `agentaddress` and `rocommunity` limited to the address NOCOne polls from.
3. Well-known applications are found by themselves: web servers, databases and caches, DNS, mail,
   PHP-FPM, Docker and the like. The operating system's own services aren't listed. Add your own
   applications to `/etc/snmp/nocone-watched-services`, one per line; a watched service that is
   missing or never starts shows as down.
4. Restart snmpd, and add the server in NOCOne with its SNMP community.

The device's Health tab then lists its services. **Service down** alerts when one fails or stops,
and **Service restarted** when one starts again or systemd restarts it, clearing after 15 minutes.

### Application figures

`/usr/share/nocone/snmp/nocone-app-stats` adds each application's own figures, such as requests per
second for NGINX, queries for MySQL or cache hits for Redis. Copy it next to the services script and
add `extend nocone-app-stats /usr/local/lib/nocone/nocone-app-stats` to snmpd.conf. Each application
needs its local status interface turned on; the device's Apps tab says what each one needs. Settings,
passwords and keys go in `/etc/snmp/nocone-apps.conf` (`KEY=value`), readable only by root and the
Debian-snmp group. Processor, memory and threads for every application come from systemd and need
nothing.

## Loop detection

Problems looks for switching (layer 2) and routing (layer 3) loops by reading several signs together, as no single one proves a loop.

Layer 2, per device, from what is already collected:

- Broadcast storm: a port taking at least 1,000 broadcast or 5,000 broadcast and multicast packets a second, at least a quarter of all its packets in.
- MAC flapping: at least 10 MAC addresses learned on a different port than at the last MAC table read (every 15 minutes) within 20 minutes. The ports they move between are where the loop most likely runs.
- A port whose LLDP neighbour is the device itself (its chassis ID is one of the device's own MAC addresses).
- Syslog that says so: loop detected or loop protect, MAC flap or MAC move, or MikroTik's "own address as source address, probably loop". BPDU guard and storm control messages count as support.
- Spanning tree reconverging: one or more topology changes a minute (dot1dStpTopChanges), three STP topology change or new root traps, or five topology messages in syslog within 15 minutes. This only supports another sign and never raises a problem by itself.

One strong sign is serious; two or more, or a storm on two ports, is critical. When two or more devices show a loop at once, a single network problem lists them, as one loop floods its whole broadcast domain. For syslog and traps to count, devices must send them to NOCOne.

Layer 3:

- A router dropping at least 50 packets a second as IP header errors (where expired time to live is counted), at least 0.5% of its packets in, while also sending ICMP Time Exceeded, or at least 50 Time Exceeded messages a second. 1,000 a second, or 5% of packets in, is critical.
- A monitored path (Path monitor) that doesn't reach its destination and repeats the same routers in order, A B A B, shows state Routing loop and opens a critical problem naming those routers.

Every loop problem also raises an alert from the rule "Network loop" (critical, kind `loop_detected`), so it reaches the alert's notification channels. It fires as soon as the problem opens, since Problems has already waited for the signs to last, and clears with the problem. A loop across several devices raises one alert under "Network". Every tenant gets the rule; turn it off under Alerts, Rules, or choose its channels there.

## Find a host

Network, Find a host (or Ctrl+K and type an IP or MAC address) shows the switch port a host is plugged into. An IP address becomes a MAC address through routers' ARP tables or the address plan; the MAC address tables of monitored switches give every port it's seen on. The host's own port is the one with no LLDP neighbour and the fewest addresses (eight or fewer counts as the host's port). A port with more may have an unmonitored switch or access point behind it. MAC address tables are read every 15 minutes, so a host that just moved can take that long to show.

## Routing tables

Each router's route count (IP-FORWARD-MIB) and default route are read every two minutes, without walking the whole table, so a full BGP table costs nothing extra. Juniper (BGP4-V2-MIB-JUNIPER) and Cisco (CISCO-BGP4-MIB) also give received, accepted and advertised prefixes per BGP peer and address family.

- A route or prefix count that moves at least a quarter (and at least 10) from its usual level is logged as an event, marked for 30 minutes, and opens the problem "The routing table changed suddenly". Falling by half or more is critical, so the "Hardware or routing problem" alert fires. A lasting change becomes the new usual within about half an hour.
- A default route that goes missing is critical, but only on a device that had one, so routers without a default by design stay quiet.
- A peer falling to no prefixes stays a warning, as its BGP session alert already covers that.

## DDoS: a sudden surge on a port

Without flows, NOCOne watches port counters. It reports a port whose incoming traffic is over the tenant's minimum (50 kpps or 500 Mbps unless changed), at least four times the level of the minutes before, and either eight times it or with a clear change in packet size.

A surge like that also happens every morning on a link whose customer starts work. So before reporting, NOCOne reads the port's graph history: if on three of the last seven days the port carried at least 60% of this level, in bits and in packets, between half an hour before and an hour after this time of day, the surge is its usual level and isn't reported. A real attack at that hour is still reported once it is well above the usual level (about 1.7 times). A new port, or a pattern seen on fewer than three days, is reported as before, and so is every surge when the graph history can't be read.

One surge crosses several ports and devices on its way, and each is reported on its own line.

## Where syslog is kept

NOCOne's packages carry a log store, VictoriaLogs (Apache 2.0, shipped unchanged; its license is in `/usr/share/doc/nocone/third-party/`). It runs as the `nocone-logs` service, which `nocone.service` starts, listens on this machine only (127.0.0.1:9430) and keeps its data in `/var/lib/nocone-logs`. Nothing has to be installed or switched on.

- Every syslog message goes to the log store, which keeps logs compressed. The Logs pages, a device's log and the syslog filter preview read from it.
- PostgreSQL keeps only the messages something reads there: the ones loop, routing, sign-in and hardware detection look for, and the ones a syslog alert rule matches. Rules and detection work as before.
- The first time a server starts with the log store, the messages already in PostgreSQL are copied to it, once, in the background. Until that finishes, searches miss the older ones.
- The store keeps 90 days. To change that, put `NOCONE_LOGS_RETENTION=180d` in `/etc/nocone/logs.env` and restart `nocone-logs` (`install.sh --log-days N` does both). It is one setting for the whole installation: a tenant's "days to keep" limits what that tenant sees, and can't keep more than the store does.
- Deleting a tenant deletes its messages from the store. A deleted device's messages stay until they age out, shown under "Removed device".
- While the store can't be reached, up to 200,000 messages wait in memory and are stored when it answers; past that the oldest are lost and counted as dropped under Settings, System. The outage shows on System health, and the Logs pages give an error. Detection and alert rules keep working throughout. Look at `systemctl status nocone-logs`.
- It stops taking messages when less than 1 GB of disk is free, rather than fill the disk.
- Back it up by copying `/var/lib/nocone-logs` with `nocone-logs` stopped, or from a filesystem snapshot. `scripts/backup.sh` doesn't include it.

To use another VictoriaLogs instead, set `NOCONE_LOGS_URL` to it. To keep syslog in PostgreSQL as before 1.4, set `NOCONE_LOGS_URL=off` (and `systemctl disable --now nocone-logs` if you don't want it running); that suits up to a few million messages a day, at about 350 bytes a message. A container image has no bundled store, and keeps syslog in PostgreSQL unless `NOCONE_LOGS_URL` names one.

## Syslog checks

Problems reads the last hour of syslog for three things alerts on single lines miss:

- Routing neighbours flapping: six or more BGP, OSPF, IS-IS or LDP up and down messages about one neighbour within an hour (serious).
- Failed logins: 20 or more within 15 minutes is a warning, 200 or more serious, with the source addresses and user names tried.
- Hardware faults the device logs: a failed power supply or fan, or overheating, within the last 30 minutes (serious).

A configuration change a device logs (Cisco CONFIG_I, Junos UI_COMMIT, RouterOS "changed by", and similar) becomes "Configuration changed by <user>" in its event log, once per user every ten minutes.

## Subscriber sessions

Each poll counts a PPPoE (or L2TP, PPTP, SSTP) concentrator's session interfaces as "PPP sessions", and MikroTik's DHCP lease count is read too. Either falling or rising a quarter from usual (and by at least 10) is logged, marked and opens a problem; falling by half is critical and raises the "Hardware or routing problem" alert. Both show with the device's other readings.

## Address theft and rogue DHCP servers

- Stolen address: a router's ARP table shows a monitored device's own interface address on a MAC address that device doesn't have (VRRP, HSRP, GLBP and CARP virtual MACs excepted). That's a duplicate address or ARP spoofing; the problem opens on the owner after 10 minutes.
- ARP flapping: an address whose MAC address changed three or more times in an hour, as a warning.
- Rogue DHCP server: a switch or router logs that it saw an untrusted DHCP server (DHCP snooping drops, MikroTik DHCP alert, "rogue" or "unknown DHCP server"), with the MAC addresses it named. Turn on DHCP snooping or MikroTik's DHCP alert and send syslog to NOCOne for this to work.

### Versions and languages

`/usr/share/nocone/snmp/nocone-versions` reports the version of each running service (from dpkg or rpm, which knows exactly what's installed, and from VictoriaMetrics, Prometheus and node_exporter themselves) and the language runtimes installed: every PHP version, Node.js, every Python 3 version, Java, Ruby, Go, .NET and Perl, with how many of their processes are running. Copy it to `/usr/local/lib/nocone/` and add to snmpd.conf:

    extend nocone-versions /usr/local/lib/nocone/nocone-versions

Finding versions takes several seconds, longer than snmpd should keep a poll waiting, so the script answers from a cache in `/var/lib/snmp/nocone-versions.cache` and refreshes it in the background once an hour. The first answer after installing is empty; versions appear at the next reading, read every ten minutes. They show on the server's Apps tab, and for every server together under Devices, Inventory.

## Network summary report

Reports opens on Summary: devices monitored and answering now, average availability, problems found and alerts raised by severity, configuration changes, the five least available devices, the ten worst problems, and ports forecast to pass 70% use within 30 days. "Print or save as PDF" lays it out for paper. As CSV it has three columns: Section, What, Value.

The monthly report (Reports, then "Monthly, per device") is one document for a calendar month with a page for each device: availability and every outage, response time, processor load, health readings, ports and traffic, alerts, problems and changes. Open it for all devices, a group or one device; it prints with a device to a page, so "Save as PDF" in the browser's print dialog keeps it. On a schedule it is sent early on the first day of each month, for the month that just ended, as an HTML file.

Any report can be sent on a schedule (daily, weekly or monthly) to an email or Telegram channel. Email gets the CSV attached. Telegram gets a message, the summary itself for the summary report, followed by the CSV as a file.

## System health and support

Settings → System health (platform administrators) shows what went wrong inside NOCOne itself.

- Every warning and error the server logs is kept there, each distinct one once with a count. Ids, addresses and numbers are taken out before two are compared, so the same fault on a hundred devices is one line. The latest occurrence is kept in full.
- Errors in people's browsers are sent to the server and listed the same way. Who had the error is not kept.
- A crash writes its stack to `crash.log` in the state directory (`/var/lib/nocone` under systemd, or `NOCONE_STATE_DIR`), and the next start records it. Without a state directory crashes are not recorded.
- Anyone signed in can use "Report a problem" in the account menu. Reports are listed on the same page.
- A fault marked fixed comes back if it happens again. Fixed ones are deleted after 30 days, and ones not seen for 90 days.

"Download support file" (or `nocone support --out support.zip` on the server, when the app won't open) makes a zip of text files: version, counts, recorded faults, reports, device models, how well each model is read (what is collected from it, what is missing and whether that was never asked for, came back empty or failed, the software versions in use and how polling goes) and which features are on. It holds no passwords, communities, tokens, device names or addresses; IP and e-mail addresses inside error messages are replaced. Nothing is sent anywhere by NOCOne.

A device whose model no profile recognises is listed under Settings → Device support and on System health. "Record" walks the device over SNMP in the background (up to ten minutes, routing and forwarding tables left out) and keeps one recording per device, with names, addresses, contacts, serial numbers and interface descriptions replaced. Send it with the support file to get the model supported. A device behind a remote collector is recorded there with `nocone capture`.
