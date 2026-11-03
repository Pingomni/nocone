# Failure and upgrade test, 2026-11-03

Run with `scripts/failure-test.py`: two server instances, 30 simulated devices polled every 5 seconds, own PostgreSQL and VictoriaMetrics, all on one machine.

| Test | What happened | Result |
|---|---|---|
| Rolling upgrade from commit 14754f8 | New schema applied under the old version, then each instance replaced in turn | Longest any device went unpolled: 5.6 s |
| One instance killed with `kill -9` | The other kept going | 6.0 s |
| Database stopped abruptly for 15 s | Servers stayed up, readiness reported it, polling recovered alone, sessions survived | Recovered without a restart |
| Metric store killed for about 30 s | 180 batches held on disk and replayed | Polling unaffected, graphs have no gap |
| Clean stop | Both instances | Exit code 0 |

## What this doesn't cover

- Everything shared one machine and a loopback network, so no real network partition, slow disk or load balancer was involved.
- The database was restarted, not failed over to a replica. Replication still isn't set up or tested.
- Only one version step was tried, and the older version can't know about features added since. It would poll a device assigned to a remote site, for example, so finish an upgrade before using new features.
- A browser's request to the instance being replaced still fails, unless a load balancer retries it. No load balancer was in the test.
