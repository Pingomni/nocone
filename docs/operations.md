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
