# Database failover and disaster recovery test, 2026-11-03

Run with `scripts/failover-test.py`: one server instance, 22 simulated devices polled every 5 seconds, real PostgreSQL 16 streaming replication, all on one machine.

| Test | What happened | Result |
|---|---|---|
| Primary stopped abruptly, replica promoted 5 s later by hand | The server had both addresses and found the new primary by itself, with no restart. The session kept working, and writes reached the new primary | All devices polled again 0.4 s after promotion, 5.7 s after the loss |
| Old primary brought back | Rewound with `pg_rewind` and rejoined as a replica | Follows the new primary, and the server never wrote to it |
| Everything lost: both databases and the key file | New cluster, `scripts/restore.sh`, key restored from the backup, `nocone migrate` | All 22 devices back, the old password works, and new polls prove the key decrypts their credentials. 7.9 s from empty to polling |

## What this doesn't cover

- Promotion was by hand. Nothing here detects a failed primary or promotes a replica, which needs a tool such as Patroni.
- Replication was asynchronous, so a primary that dies can lose its last moments of writes. This test didn't measure that loss.
- Everything shared one machine and a loopback network, so there was no real network partition.
- The disaster recovery part restored the database only, not graph history. The backup records a metric store snapshot name, and copying that off the machine is a separate step.
- The database was small. A real rebuild takes as long as the data needs.
