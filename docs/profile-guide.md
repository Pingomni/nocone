# Writing a device profile

A profile tells NOCOne how to recognise a device family and what to collect. It's a YAML file in `internal/profile/embedded/`.

```yaml
id: acme
name: Acme OS
vendor: Acme
type: network
extends: generic           # inherit standard MIBs; required for all but generic
provenance: [ACME-MIB]     # required: where each OID came from
match:
  sys_object_id: [1.3.6.1.4.1.99999]   # the longest match wins
entities:
  - id: acme-temperature
    kind: sensor
    subtype: temperature
    table: 1.3.6.1.4.1.99999.1.2.1     # rows are <table>.<column>.<index>
    name: "{2}"                        # column 2; {2|3|index} uses the first with a value
    value: 3
    unit: "°C"
    scale: 0.1
    state: 4
    states:
      "1": {text: OK, level: ok}
      "2": {text: Hot, level: critical}
    interval: 300
```

Rules:

- Use only published MIBs and your own captures. **Never copy from another monitoring product.**
- A spec with the same `id` as an inherited one replaces it.
- Values can use `percent`, `percent_free`, `unit_col`, `exponent` and `unit_map`. Attributes can read a column, part of the row's index, or use `format: ip`, `mac`, `ticks` or `map`.
- Single values use `scalar` rather than `table`.

Check it, then add a test with a recording:

```bash
nocone profile lint
nocone capture --host 192.0.2.1 --out testdata/snmprec/acme.snmprec   # reads the community from standard input
nocone-sim -recording testdata/snmprec/acme.snmprec -devices 1 -port 16100
```

`capture` replaces addresses, names, serial numbers and contact details, but **review the file before sharing it**: free text can still identify a network.

## Checking against the vendor's MIB

Every vendor table should be checked against the MIB it came from. Put the vendor's MIB files, named `*.mib`, in a directory and run:

```bash
python3 scripts/check-profile-mibs.py DIRECTORY internal/profile/embedded
```

It prints what each table and column resolves to, so you can read them against what the profile claims. This proves the numbers are right, not that a device reports them the way the MIB says, so real hardware is still needed.

