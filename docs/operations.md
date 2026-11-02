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

## Service levels

These are proposed targets, not measured or promised:

| Measure | Target |
|---|---|
| Web UI availability | 99.9% monthly |
| Polls completed on time | 99% |
| Alert raised after a failure | Within 2 minutes |
| Notification sent after an alert | Within 30 seconds |
