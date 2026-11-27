# Vendor logos

Logos of the brands NOCOne supports, kept here so that nothing is fetched from elsewhere when the app runs. They name the equipment being monitored. They don't suggest that any vendor endorses NOCOne.

The files come from [Simple Icons](https://simpleicons.org) 15.22.0, unchanged. See `SIMPLE-ICONS-DISCLAIMER.md`. The collection is released under CC0, but that doesn't cover every icon, and **each logo remains its owner's trademark**. Check with a lawyer before release. `guidelines: true` in `vendors.json` marks the brands that publish their own rules for using their logo.

Two aren't from that collection: `hpe.svg` is HPE's 2025 logo as published on hpe.com (the copy on Wikimedia Commons, rebuilt as filled shapes), and `brocade.svg` is Brocade's logo from Wikimedia Commons, flattened to plain paths without the ® mark. Both are drawn in one color.

Arista, Aruba, Extreme, Microsoft and APC have no logo here yet, so those devices show their initial instead. A related company's logo is never used in their place.

## Add, replace or remove a logo

1. Put an SVG in this folder, named `<slug>.svg`, or delete one. It must hold only `<path>` shapes.
2. Add or remove its entry in `vendors.json`. `profiles` lists the device profiles it belongs to.
3. Run `python3 scripts/gen-vendor-logos.py`. This checks the files and writes `web/src/lib/vendorLogos.ts`.
