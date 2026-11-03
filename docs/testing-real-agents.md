# Testing against real software

Most tests use simulators or stand-ins, because they run anywhere. A few also run against real Net-SNMP and OpenLDAP if you point them there, and are skipped otherwise. No root is needed: `apt-get download` the packages and unpack them with `dpkg-deb -x`.

## Net-SNMP

`snmpd.conf`:

```
agentAddress udp:127.0.0.1:16161
rocommunity labpublic 127.0.0.1
createUser labuser SHA-256 "authpass-lab-1" AES "privpass-lab-1"
createUser labsha SHA "authpass-lab-2"
rouser labuser priv
rouser labsha auth
sysName lab-netsnmp
sysLocation Scratch lab
```

```bash
snmpd -f -C -c snmpd.conf --persistentDir=./persist
NOCONE_TEST_SNMPD=127.0.0.1:16161 go test ./internal/poller/ -run RealAgent
```

## OpenLDAP

The server needs the entries the test signs in as: `cn=search` (password `lab-search-secret`), and `uid=alice`, `uid=olga` and `uid=bob` under `ou=people,dc=lab,dc=test`, with the passwords `alice-lab-secret`, `olga-lab-secret` and `bob-lab-secret`. Alice belongs to `cn=noc-admins,ou=groups,dc=lab,dc=test` and Olga to `cn=noc-ops`, both `groupOfNames`.

```bash
NOCONE_TEST_LDAPS=ldaps://127.0.0.1:13891 NOCONE_TEST_LDAP_CA=cert.pem go test ./internal/auth/ -run RealDirectory
```

## What this doesn't prove

A Linux host's agent is real SNMP, but it isn't a router: it says nothing about any vendor's tables. OpenLDAP isn't Active Directory: nested groups, `sAMAccountName` and `objectGUID` are still untested.
