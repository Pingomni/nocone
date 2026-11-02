# Install and operate NOCOne

These steps have been tested only where marked. Everything else is written for release but not yet run.

## Requirements

- Linux on x86-64
- PostgreSQL 16 or newer
- VictoriaMetrics 1.155 or newer
- For ping checks, the `CAP_NET_RAW` capability, which the included service file grants. Without it, NOCOne falls back to TCP probes.

## Install from a package

```bash
sudo dpkg -i nocone_*.deb     # or: sudo rpm -i nocone-*.rpm
sudo cp /etc/nocone/nocone.env.example /etc/nocone/nocone.env
sudo -e /etc/nocone/nocone.env
head -c 32 /dev/urandom | base64 | sudo tee /etc/nocone/secret.key >/dev/null
sudo nocone cert generate --host "$(hostname -f)" --cert /etc/nocone/tls.crt --key /etc/nocone/tls.key
sudo chown -R nocone:nocone /etc/nocone && sudo chmod 640 /etc/nocone/*
sudo systemctl enable --now nocone
sudo -u nocone sh -c 'set -a; . /etc/nocone/nocone.env; nocone user create --username admin'
```

The last command prints a generated password once. **Back up `/etc/nocone/secret.key` separately:** without it, stored device credentials and two-factor secrets can't be read.

## Back up and restore

Backups need a database role that bypasses row-level security, because the application's own role can't read tenant rows without a tenant set. A dump made with the application's role fails. Create the role once:

```sql
CREATE ROLE nocone_backup LOGIN PASSWORD '...' BYPASSRLS;
GRANT pg_read_all_data TO nocone_backup;
```

```bash
export NOCONE_BACKUP_DATABASE_URL='postgres://nocone_backup:...@127.0.0.1:5432/nocone'
scripts/backup.sh /var/backups/nocone
# Into an empty database owned by nocone, as a superuser: CREATE DATABASE restored OWNER nocone;
scripts/restore.sh /var/backups/nocone/nocone-TIMESTAMP "$ADMIN_DATABASE_URL"
```

Restoring into an empty database was tested on 2026-11-02: migrating the copy forward, signing in, and decrypting stored device credentials all worked. The script stops with an error if a dump looks incomplete.

The script records a VictoriaMetrics snapshot name. Graph history lives in that snapshot, under VictoriaMetrics' data folder, so copy it elsewhere too. Restoring graph history hasn't been tested.

## Upgrade

1. Back up.
2. Install the new package. The service runs `nocone migrate` when it starts.
3. Check `/readyz` and the Events page.

Migrations can be rolled back one at a time with goose, but restoring the backup is the safer way back.

## Scale out

`NOCONE_ROLES` chooses what each instance runs: `api`, `poller`, `alerts`, `ingest`, `checks`. Several instances can run the same role against one database:
polls and checks are claimed with row locks, and only one instance evaluates alerts at a time. All instances currently need direct access to PostgreSQL and VictoriaMetrics.

## Grafana

Add VictoriaMetrics as a Prometheus data source. The metrics are `nocone_port_in_octets_total`, `nocone_port_out_octets_total`, `nocone_device_up`, `nocone_device_latency_ms`, `nocone_device_cpu_percent` and `nocone_entity_value`.
These have tenant labels, so don't give one Grafana to several tenants.

## FIPS mode

Go's FIPS 140-3 module can be chosen at build time: `GOFIPS140=latest go build ./cmd/nocone`, then run with `GODEBUG=fips140=only`. Not yet validated with NOCOne: Argon2id isn't an approved algorithm, so it would need replacing for strict compliance.
