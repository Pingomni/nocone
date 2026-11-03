# Licensing and clean-room rules

This is an engineering risk summary, not legal advice. **Have an IP lawyer review it before
Phase 1 starts**, especially if the product will be sold or distributed.

## The problem

Observium CE ships under the "Observium License Version 1.0" (`LICENSE.COMMUNITY`). It is not
a standard open source license:

- Clause 2 allows copying and distributing the software **in unmodified form**, as the entire package.
- Clause 3 allows distributing modifications only **in a form separate from the Software, such as patches**.
- It grants no right to publish a standalone derivative work, and it does not offer relicensing.

So translating the PHP into Go is the risky path. A language change does not by itself stop a
translation from being a derivative work. Copyright protects expression; ideas and functionality
are not protected in the same way. The safer approach is to build from a functional specification
and from public standards.

Commentary on this is unsettled. A clean room is a defence rather than a legal requirement, and
AI-assisted clean-room work is expected to get extra scrutiny.

## Known gap in this plan

The planning documents were produced by an AI tool that read parts of the Observium source and
decoded `definitions.dat`. They were kept to inventory numbers, subsystem names and architecture,
but they are **not** a clean-room artifact. Ask the lawyer whether they may be used as they are, or
whether the feature specification must be rewritten from public docs and from using the product.

The same concern applies to any coding session or person with access to the source. For strong
protection, the people and AI sessions that write the Go code must have no access to the Observium
source tree.

## Rules

### Must not do

- Port, translate or paraphrase Observium PHP, Python, SQL, JS, CSS or templates.
- Convert `definitions.dat` or the definition arrays into our profiles. They are a large part of
  the product's value, and generating profiles from them would be derivation.
- Copy its database schema, migrations, config key names, regexes, rewrite tables, graph definitions or tests.
- Reuse its logos, images, page layouts or the "Observium" name in our product name or branding.
- Paste Observium code into an AI prompt while writing project code.

### Allowed, subject to the lawyer's review

- Implement open standards: SNMP RFCs, standard MIBs (IF-MIB, ENTITY-MIB, BGP4-MIB and others), syslog RFCs.
- Write profiles from **vendor-published MIBs and docs** and from captures of devices we are allowed to test.
- Learn behaviour from public docs and from running the product as a user. Note what it does, not how.
- State factual compatibility, such as "imports data from Observium", if counsel agrees.

## Process

1. **Separate roles.** Analysts may see the original and write a functional spec. Implementers must not see the original.
2. **Review the spec** for copied material before it reaches implementers.
3. **Record provenance.** Each profile records its sources: MIB file, vendor document, capture ID.
4. **Keep the source out of the build.** Implementer machines and CI do not hold the reference copy.
5. **Keep records:** who had access, when, and the spec review history.

## Third-party data

| Data | Source to use |
|---|---|
| MIB files | Download from vendors and IETF; the MIB files carry their own vendor terms, so check before redistributing |
| MAC vendor (OUI) list | IEEE public registry |
| Icons | An openly licensed icon set; check each vendor logo's trademark terms |

## Questions for the lawyer

1. May the current planning documents be used, or must the spec be redone?
2. How much separation is enough for AI-assisted development?
3. Is a data importer for existing Observium installs acceptable?
4. Does anything change between internal use, SaaS, and selling or open-sourcing the product?
5. Patent and trademark checks in the target markets, since a clean room does not address patents.
6. May NOCOne show vendor logos to identify monitored equipment? `brand/vendors` holds 17 of them, and six of those brands publish rules for using their logo. Is this acceptable in a commercial product, and should any be removed?

## Sources

- [Reed Smith: Clean room coding in the age of AI](https://www.reedsmith.com/our-insights/blogs/technology-law-dispatch/102nbig/clean-room-coding-in-the-age-of-ai-who-owns-the-code/)
- [LWN discussion on rewrites and derivative works](https://lwn.net/Articles/1061635/)
- [Clean-room design overview (EPFL Graph Search)](https://graphsearch.epfl.ch/concept/75034)
