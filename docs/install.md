# Install and operate NOCOne

These steps have been tested only where marked. Everything else is written for release but not yet run.

## Requirements

- Linux on x86-64
- PostgreSQL 16 or newer
- VictoriaMetrics 1.155 or newer
- For ping checks, the `CAP_NET_RAW` capability, which the included service file grants. Without it, NOCOne falls back to TCP probes.

## Install with one command

On a fresh Ubuntu 22.04 or newer, or Debian 12 or newer, on x86-64:

```bash
curl -fsSL https://raw.githubusercontent.com/Pingomni/nocone-releases/main/install.sh | sudo bash
```

or, to serve it at your own name with a Let's Encrypt certificate:

```bash
curl -fsSLO https://raw.githubusercontent.com/Pingomni/nocone-releases/main/install.sh
sudo bash install.sh --domain noc.example.com --email you@example.com
```

The script downloads the latest release, checks it against NOCOne's release key, and installs it
with everything it needs on the same server: PostgreSQL, the metric store (VictoriaMetrics, at a
pinned version checked against its published checksum), a database with a generated password, the
encryption key, HTTPS and the first administrator. At the end it prints the address and a first
password, which must be changed at the first sign-in.

| Option | Meaning |
| --- | --- |
| `--domain NAME` | Serve `https://NAME` with a Let's Encrypt certificate. The name must already point at the server, with ports 80 and 443 reachable from the internet. Without it NOCOne makes its own certificate, which browsers warn about. |
| `--email ADDRESS` | Where Let's Encrypt sends expiry warnings. |
| `--port NUMBER` | The HTTPS port. Default 443. |
| `--version X.Y.Z` | Install that version instead of the latest. |
| `--package FILE` | Install a `.deb` you already have, with `FILE.sig` beside it. For servers with no way out to GitHub. |
| `--repo OWNER/NAME` | Where releases come from. Default `Pingomni/nocone-releases`, which is public. |
| `--admin NAME` | The first administrator's username. Default `admin`. |
| `--dry-run` | Say what would be done, and change nothing. |

For a private repository, set `NOCONE_UPDATE_TOKEN` to a token that can read its releases, and
fetch the script with the same token. Running the script again is safe: it brings the package up
to date and leaves settings, data and passwords alone. After that, new versions are installed
from Settings, Updates.

Syslog, trap and flow listeners stay off until you turn them on in `/etc/nocone/nocone.env`, for
your network equipment only.

### Change the HTTPS certificate later

Settings, System, **HTTPS certificate** shows the certificate being served and can replace it,
with no restart:

- **Let's Encrypt**: enter the domain name, and an email if you want warnings. NOCOne gets the
  certificate itself and renews it before it runs out. The name must point at the server, and
  Let's Encrypt must reach it on port 443, or on port 80 when NOCOne answers on another port.
- **My own certificate**: paste or pick the certificate with its intermediate certificates, and its
  private key, in PEM form. The key is stored encrypted with the server's key. A key with a
  password is refused; save it without one first with `openssl pkey -in key.pem -out plain.pem`.
- **Self-signed**: for a name only reachable inside your network. Browsers warn about it.

**Go back to the installer's certificate** returns to the files `NOCONE_TLS_CERT` and
`NOCONE_TLS_KEY` name. The card only appears when NOCOne serves HTTPS itself: behind nginx or
another proxy, the certificate is set there. `NOCONE_ACME_DIRECTORY` points NOCOne at another ACME
service, such as Let's Encrypt's staging one, `https://acme-staging-v02.api.letsencrypt.org/directory`.

Syslog is kept in a log store that comes inside the package (VictoriaLogs), for 90 days;
`--log-days N` changes that. See "Where syslog is kept" in [operations.md](operations.md).

Tested on Ubuntu 24.04 on 2026-11-12 only in part: the release lookup, the signature check and a
full `--dry-run`. A complete run on a clean machine, the Let's Encrypt path and the older systems
that need PostgreSQL from its own repository are written but not yet run.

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

## Brand it for the client

An installation belongs to one client, so it has one brand: a product name, logo, accent colour, a note on the sign-in page and a help link. Set them as part of the install, before anyone signs in:

```bash
sudo -u nocone sh -c 'set -a; . /etc/nocone/nocone.env; nocone brand set \
  --name "Example NMS" --accent "#1D4ED8" --logo /path/to/logo.png \
  --login-note "Example Networks staff only." --support-url https://support.example.com'
```

The logo is a PNG, JPEG or WebP under 512 KB. The name then appears on every page, the sign-in page, the browser tab, alert messages, report emails, authenticator apps and the collector kit. `nocone brand show` prints what is set and `nocone brand reset` goes back to NOCOne. A platform administrator can change the same later under Settings, Branding. File names, service names and the `X-NOCOne-Signature` webhook header don't change.

## Install behind an existing nginx

`deploy/install-public.sh DOMAIN PACKAGE.deb VICTORIA_METRICS_BINARY`, run as root, does all of the above on one server, using a local PostgreSQL. NOCOne and its metric store listen on loopback, and nginx serves the domain with a Let's Encrypt certificate. The script doesn't change other nginx sites. Syslog, trap and flow listeners stay off until you open them to your network equipment only. Tested on Ubuntu 24.04 on 2026-11-03.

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

## Database failover

List every PostgreSQL server in the address, and NOCOne finds whichever accepts writes:

```
NOCONE_DATABASE_URL=postgres://nocone:...@db1:5432,db2:5432/nocone?sslmode=require&target_session_attrs=read-write
```

Nothing in NOCOne promotes a replica, so use a tool such as Patroni, or run `pg_ctl promote` by hand. Before an old primary starts again, rewind it and make it a replica: if it comes back as a primary, both servers accept writes. The steps are in `scripts/failover-test.py`, and the results are in `docs/results/failover-test-2026-11-03.md`.

## Scale out

`NOCONE_ROLES` chooses what each instance runs: `api`, `poller`, `alerts`, `ingest`, `checks`. Several instances can run the same role against one database:
polls and checks are claimed with row locks, and only one instance evaluates alerts at a time. All instances currently need direct access to PostgreSQL and VictoriaMetrics.

## Single sign-on

Works with any OpenID Connect provider, such as Keycloak, Entra ID, Okta or Google. Tested only against a stand-in provider so far.

```bash
NOCONE_OIDC_ISSUER=https://idp.example.com/realms/main
NOCONE_OIDC_CLIENT_ID=nocone
NOCONE_OIDC_CLIENT_SECRET=...
NOCONE_OIDC_REDIRECT_URL=https://nocone.example.com/api/v1/auth/oidc/callback
NOCONE_OIDC_TENANT=Default     # new accounts join this tenant
NOCONE_OIDC_ROLE=viewer        # with this role; an administrator can raise it
```

Accounts are linked by the provider's stable subject. If someone's username already belongs to a local account, sign-in is refused rather than taking that account over.


### Directory sign-in (LDAP or Active Directory)

```
NOCONE_LDAP_URL=ldaps://dc1.example.com        # or ldap:// with NOCONE_LDAP_STARTTLS=true
NOCONE_LDAP_CA_FILE=/etc/nocone/directory-ca.pem
NOCONE_LDAP_BASE_DN=dc=example,dc=com
NOCONE_LDAP_BIND_DN=cn=nocone-search,ou=services,dc=example,dc=com
NOCONE_LDAP_BIND_PASSWORD_FILE=/etc/nocone/ldap-bind.pass
NOCONE_LDAP_ADMIN_GROUP=cn=noc-admins,ou=groups,dc=example,dc=com
NOCONE_LDAP_OPERATOR_GROUP=cn=noc-ops,ou=groups,dc=example,dc=com
NOCONE_LDAP_ROLE=viewer       # for everyone else, or `none` to refuse them
NOCONE_LDAP_TENANT=Default
```

Roles follow the directory's groups at every sign-in. Local accounts keep working when the directory is down, so keep one local administrator. A directory entry can't sign in under a local account's name. Unencrypted connections are refused unless the directory is on the loopback address.

### SAML

```
NOCONE_SAML_ROOT_URL=https://nocone.example.com
NOCONE_SAML_METADATA_URL=https://idp.example.com/metadata   # or NOCONE_SAML_METADATA_FILE
NOCONE_SAML_CERT=/etc/nocone/saml.crt      # from: nocone cert generate --rsa --host nocone.example.com --cert ... --key ...
NOCONE_SAML_KEY=/etc/nocone/saml.key
NOCONE_SAML_TENANT=Default
NOCONE_SAML_ROLE=viewer
```

It's easiest to set this up in Settings, System, Sign-in, SAML, which needs no file or command and has a Microsoft guide. The lines above are for setting it in the config file instead.

Give your identity provider `https://nocone.example.com/api/v1/auth/saml/metadata` as the entity ID and `https://nocone.example.com/api/v1/auth/saml/acs` as the reply address, and set it to send a persistent name ID. With a metadata address, the metadata is read again about every 6 hours when someone signs in, so a replaced certificate is picked up.

**Microsoft Entra ID**

1. In the [Entra admin center](https://entra.microsoft.com), go to Entra ID, Enterprise apps, All applications. Choose New application, Create your own application, and the non-gallery choice.
2. Open Single sign-on, choose SAML, and edit Basic SAML Configuration:
   - Identifier (Entity ID): `https://nocone.example.com/api/v1/auth/saml/metadata`
   - Reply URL: `https://nocone.example.com/api/v1/auth/saml/acs`
   - Sign on URL: `https://nocone.example.com/api/v1/auth/saml/start`
3. Leave Attributes & Claims as they are. The `name` claim becomes the username.
4. Under SAML Certificates, copy App Federation Metadata Url into NOCOne.
5. Add the people or groups under Users and groups.
6. In NOCOne, test, turn it on and save. Then sign in from a private window while you stay signed in as a local administrator.

To decide who gets which tenant, add access rules on the same page: a person, a group or everyone, with a tenant, a role and optionally some device groups. SAML is for the whole installation, so one sign-in reaches every tenant the rules give. A rule for a person beats one for a group, and people no rule matches get the default or are refused. Rules are applied at every sign-in and replace a role set by hand. For groups, add a group claim in Entra (Groups assigned to the application, Group ID).

Settings shows why the last sign-in failed. At Microsoft, AADSTS700016 means a wrong Identifier, AADSTS50011 a wrong Reply URL, and AADSTS50105 that the person isn't assigned.

 SAML needs HTTPS. If both SAML and OIDC are set, the sign-in page offers SAML.

### User provisioning (SCIM)

Point your identity provider at `https://nocone.example.com/scim/v2`, and give it a writable API token from a dedicated administrator account. If that account is disabled, provisioning stops.

It manages only accounts it created, so it can't see or change local users, and can't take a local user's name. Those accounts sign in through SSO or the directory, never by password. The `roles` attribute sets `admin`, `operator` or `viewer`, and the default is `viewer`. Groups aren't provisioned.

## Agent

For what SNMP can't see from inside a Linux host. Create a device in NOCOne and a read-and-write API token, then:

```bash
NOCONE_TOKEN=noc_... nocone-agent --server https://nocone.example.com --device DEVICE_ID
```

It reports memory, load, disk use, services and package counts on Linux, with fewer readings on FreeBSD and Windows. Its readings keep history, so they have graphs and alert rules can look back over them.

### Your own measures

Add commands and logs to `/etc/nocone-agent.conf` (on Windows, `%ProgramData%\nocone-agent\agent.conf`). The file must belong to root and be writable only by root, because the agent runs what it says.

```
# A command's first line becomes the value: a number, a number and a unit ("12 ms"), or text.
command mail_queue = /usr/sbin/postqueue -j | wc -l
command nginx_active = curl -s http://127.0.0.1/nginx_status | awk '/Active/ {print $3}'

# How many new lines match the pattern since the last report; the last one is shown with it.
log ssh_failures = /var/log/auth.log ~ Failed password

# How long a command may run (default 10s).
timeout = 10s
```

Run `nocone-agent --check` to see what each gives without reporting. Logs are counted from when the agent first sees them, and rotation is followed. The readings appear on the device under Health, Custom metrics, and alert rules for custom metrics can use them.

## Custom metrics

Devices, Custom metrics reads measures from a web API that answers JSON, or from a Prometheus endpoint, on a schedule. Each source belongs to a device; its readings get history and can be used in alert rules. Try a source before saving it to see what it reads.

## Templates

Devices, Templates bundles what to watch on a kind of device: custom OIDs, custom metric sources (with `{host}` in the address standing for each device's address), alert rules and variable values. Link a template to devices or to device groups and they all get it; a device that joins or leaves a linked group gains or loses it within a minute. A template's rules cover only its devices.

Two ready-made templates come with NOCOne: a Linux server read through Prometheus node exporter, and a UPS read over SNMP through the standard UPS MIB. Export writes a template to a file without its devices, groups or source headers; Import a file creates one from it.

## Alert rules over time and per-device limits

A condition can look at a measure over a period: its average, lowest or highest over 15 minutes, how much it changed in an hour, or that nothing arrived for 10 minutes. Written as text, these are `avg(value,15m)`, `min(...)`, `max(...)`, `delta(...)` and `nodata(...)`.

A condition's value can be a variable such as `{$CPU_HIGH}`. Each device uses its own device field of that name when it has one, and otherwise the default set under Alerts, Variables.

## Grafana

Add VictoriaMetrics as a Prometheus data source. The metrics are `nocone_port_in_octets_total`, `nocone_port_out_octets_total`, `nocone_device_up`, `nocone_device_latency_ms`, `nocone_device_cpu_percent` and `nocone_entity_value`.
These have tenant labels, so don't give one Grafana to several tenants.

## FIPS mode

Go's FIPS 140-3 module can be chosen at build time: `GOFIPS140=latest go build ./cmd/nocone`, then run with `GODEBUG=fips140=only`. Not yet validated with NOCOne: Argon2id isn't an approved algorithm, so it would need replacing for strict compliance.

## Updating

A platform administrator updates an installation from **Settings, Updates**. The page shows the
installed version and the latest release, with its notes, and one button installs it.

What the button does, as root, through `nocone-update.service`:

1. Downloads the release's package and its signature from GitHub.
2. Checks the signature against the release key built into the installed version. A package that
   isn't signed with that key is refused, whatever repository it came from.
3. Backs up the database to `/var/backups/nocone/nocone-before-VERSION.dump`, keeping the last five.
4. Installs the package and restarts the service, then waits for it to answer.

The service itself runs without privileges. It leaves a request naming only a version number in
`/var/lib/nocone/update/`; `nocone-update.path` starts the helper when the request appears. The
helper refuses a version that isn't newer than the one installed.

Settings, in `/etc/nocone/nocone.env`:

| Setting | Meaning |
| --- | --- |
| `NOCONE_UPDATE_REPO` | The GitHub repository releases come from, as `owner/name`. Default `Pingomni/nocone-releases`, which is public. |
| `NOCONE_UPDATE_TOKEN` | A token that can read the repository's releases. Only for a private repository. |
| `NOCONE_UPDATE_API` | The API address of a GitHub Enterprise server. Default `https://api.github.com`. |

The server needs outbound HTTPS to `api.github.com` and `objects.githubusercontent.com`. From a
shell, `nocone update check` compares the installed version with the latest release. An
installation that wasn't installed from the package, such as a container, shows the new version
but is updated the way it was installed.

To restore the database after an update that went wrong:
`sudo -u postgres pg_restore --clean --if-exists -d nocone /var/backups/nocone/nocone-before-VERSION.dump`.

### Publishing a release

A release is a GitHub release tagged `vX.Y.Z` carrying `nocone_X.Y.Z_amd64.deb` and
`nocone_X.Y.Z_amd64.deb.sig`. Either:

- run `scripts/release.sh X.Y.Z` on the build machine, which builds and signs both files (add
  `--publish` to create the release with the GitHub CLI), or
- push the tag, and the Release workflow builds, signs and publishes, using the repository secret
  `NOCONE_RELEASE_KEY`.

The release key is made once with `nocone release keygen --out FILE`, which prints its public
half; that goes in `internal/update/sign.go` as `ReleaseKey`. Keep the private half safe and
backed up offline: installations trust only that key, so losing it means every installation has
to be updated by hand once, to a version built with a new key.
