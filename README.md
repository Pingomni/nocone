# NOCOne

A self-hosted, auto-discovering network monitoring platform written in Go, from the PingOmni family
alongside RadiusOne and DNSOne: auto-discovery, SNMP polling, graphs, alerts, syslog and flows. The
name still needs a trademark search.

**Status: 1.0.** It runs in production at one site, on real routers and switches. Most device
profiles are written from published MIBs and haven't met real hardware yet.
See [TODO.md](TODO.md) for exactly what's done, partly done and not done.

## Install

One command installs everything on a fresh Ubuntu 22.04 or newer, or Debian 12 or newer (x86-64):
NOCOne, PostgreSQL, the metric store, HTTPS and the first administrator.

```bash
curl -fsSL https://raw.githubusercontent.com/Pingomni/nocone-releases/main/install.sh | sudo bash
```

To serve it at your own name with a Let's Encrypt certificate:

```bash
curl -fsSLO https://raw.githubusercontent.com/Pingomni/nocone-releases/main/install.sh
sudo bash install.sh --domain noc.example.com --email you@example.com
```

At the end it prints the address and a first password. `sudo bash install.sh --dry-run` shows what
it would do without changing anything, and running it again is safe. Later versions are installed
from Settings → Updates. Every option is in [docs/install.md](docs/install.md).

Releases and the installer are public at [Pingomni/nocone-releases](https://github.com/Pingomni/nocone-releases).
Publish one with `scripts/release.sh X.Y.Z --publish`.

## Build from source, for development

Only for working on NOCOne itself. Needs Go 1.27, Node.js, PostgreSQL 16 and VictoriaMetrics.
`scripts/dev.sh` expects the last two under `~/.local` and needs no root or Docker.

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
| [docs/source-analysis.md](docs/source-analysis.md) | What a scan of the reference system found: size, subsystems, weaknesses |
| [docs/feature-gap.md](docs/feature-gap.md) | What the reference system does that NOCOne doesn't yet, in priority order |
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

Another product's source may be read outside this repository to understand what such a system does.
It is **not** part of this project, and nothing from it is copied or translated here.
