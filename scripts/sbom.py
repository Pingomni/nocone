#!/usr/bin/env python3
"""Writes a CycloneDX software bill of materials for the Go and npm dependencies that ship."""
import json
import pathlib
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
listing = subprocess.run(["go", "list", "-deps", "-f", "{{with .Module}}{{.Path}} {{.Version}}{{end}}", "./cmd/nocone", "./cmd/nocone-agent"],
                         cwd=ROOT, capture_output=True, text=True, check=True).stdout
components = {}
for line in listing.splitlines():
    parts = line.split()
    if len(parts) == 2:
        components[f"pkg:golang/{parts[0]}@{parts[1]}"] = {"type": "library", "name": parts[0], "version": parts[1], "purl": f"pkg:golang/{parts[0]}@{parts[1]}"}
lock = json.loads((ROOT / "web/package-lock.json").read_text())
for path, info in lock.get("packages", {}).items():
    if path and not info.get("dev") and not info.get("devOptional") and "node_modules/" in path:
        name = path.split("node_modules/")[-1]
        purl = f"pkg:npm/{name}@{info.get('version')}"
        components[purl] = {"type": "library", "name": name, "version": info.get("version"), "purl": purl}
json.dump({"bomFormat": "CycloneDX", "specVersion": "1.5", "version": 1, "components": sorted(components.values(), key=lambda c: c["purl"])}, sys.stdout, indent=1)
