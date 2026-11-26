# Software shipped with NOCOne's packages

| Program | Version | License | From |
|---|---|---|---|
| VictoriaLogs | 1.54.0 | Apache-2.0 | https://github.com/VictoriaMetrics/VictoriaLogs |

VictoriaLogs is shipped unchanged, as the program its publisher released, and runs as the
`nocone-logs` service. Its license is in `VictoriaLogs-LICENSE`, installed to
`/usr/share/doc/nocone/third-party/`. `scripts/fetch-logstore.sh` holds the version and the
checksum the download is checked against; change both together.
