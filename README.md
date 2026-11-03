# NOCOne

A self-hosted, auto-discovering network monitoring platform written in Go, from the PingOmni family
alongside RadiusOne and DNSOne. It aims to cover the same job as Observium CE 26.1 (auto-discovery,
SNMP polling, graphs, alerts, syslog) with a modern architecture. The name still needs a trademark
search before public use.

**Status: pre-release.** Works end to end against simulated devices, but hasn't been tested against real equipment or reviewed for release.
See [TODO.md](TODO.md) for exactly what's done, partly done and not done.

## Run it locally

Needs Go 1.27, Node.js, PostgreSQL 16 and VictoriaMetrics. `scripts/dev.sh` expects the last two under
`~/.local` and needs no root or Docker.

```bash
make dev-up                 # start PostgreSQL and VictoriaMetrics in .dev/
source .dev/env             # load local settings
make build                  # build the web app and the bin/nocone binary
./bin/nocone migrate
./bin/nocone user create --username admin    # prints a generated password once
./bin/nocone server         # http://127.0.0.1:8080

go build -o bin/nocone-sim ./cmd/nocone-sim
./bin/nocone-sim            # simulated switches on UDP 16100+, community "public"
make test                   # needs make dev-up and source .dev/env first
```

## Read in this order

| File | What it holds |
|---|---|
| [docs/licensing.md](docs/licensing.md) | **Read first.** Why this cannot be a line-by-line port, and the rules to follow |
| [docs/source-analysis.md](docs/source-analysis.md) | What the scan of Observium CE 26.1 found: size, subsystems, weaknesses |
| [docs/enterprise-plan.md](docs/enterprise-plan.md) | **Current plan:** enterprise requirements, stack, team and delivery stages |
| [docs/architecture.md](docs/architecture.md) | Earlier target design and improvements; the enterprise plan wins where they differ |
| [docs/tools.md](docs/tools.md) | Chosen tools, versions, licenses, and rejected alternatives |
| [brand/BRAND.md](brand/BRAND.md) | Name, logo files, teal colors and chart colors |
| [docs/install.md](docs/install.md), [docs/operations.md](docs/operations.md) | Install, back up, upgrade and run it |
| [docs/results/](docs/results/) | Load test results |
| [docs/mockups/](docs/mockups/) | UI concepts with sample data: NOC overview, executive report, device detail, live chart demo |
| [web/](web/) | React frontend demo using uPlot, ECharts, Cytoscape.js and React Grid Layout |
| [TODO.md](TODO.md) | The full do list, by phase, with exit criteria and estimates |

## Summary of the decisions

- **Language:** Go 1.27.
- **Data:** PostgreSQL for inventory and state, VictoriaMetrics for time series, ClickHouse for
  logs and flows at larger sites. No RRD files.
- **Delivery:** one binary with several roles, so a small site runs one process and a large
  site scales each role and runs remote collectors.
- **Device support:** data-driven YAML profiles, written new from vendor MIBs and real device
  captures.
- **Web UI:** React and TypeScript with uPlot charts, using only the public REST API.

## Reference copy

The Observium source that was scanned is in `~/observium-download/observium`. It is **not**
part of this project. Nothing from it may be copied here; see the licensing doc.
