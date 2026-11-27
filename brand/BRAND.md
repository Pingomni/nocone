# NOCOne brand

**Status: name and direction approved by the owner on 2026-11-02.** A trademark search is still needed before public use.

## Name

**NOCOne**: your network operations center (NOC), in one product. It follows RadiusOne and DNSOne.

| Rule | Detail |
|---|---|
| Spelling | `NOCOne`, one word, with NOC in capitals |
| Spoken | "N-O-C One" or "knock one" |
| In logos | NOC in the ink color and One in teal, so it can't be read as "no cone" |
| Tagline (proposal) | "Many devices, one view." |

### How it differs from PingOmni Monitor

| | PingOmni Monitor | NOCOne |
|---|---|---|
| Watches | Websites, APIs and certificates, from outside | Routers, switches, ports and sensors, from inside |
| How | External checks | SNMP, gNMI, flows and syslog |
| Runs | Hosted | On the customer's own servers |

### Checks so far (2026-11-02)

- Web searches for "NOCOne" and "NOC One" found no network monitoring product with that name. **This is not a trademark clearance.**
- `nocone.com` and `noc.one` are already registered, as they have name servers. A product page at `pingomni.com/nocone/` avoids needing either.

## Logo

| File | Use |
|---|---|
| `nocone-icon.svg`, `.png` | The Pulse mark on a teal tile, for places that need a filled square. The app itself (header, sign-in, browser tab, installed-app icon) uses the bare mark with no tile, at the owner's request on 2026-11-27 |
| `nocone-logo-light-bg.svg`, `.png` | Website and documents on light backgrounds |
| `nocone-logo-dark-bg.svg`, `.png` | Dark backgrounds |
| `nocone-mark.svg` | Menus; follows the visitor's light or dark setting |
| `nocone-mark-light-bg.svg`, `nocone-mark-dark-bg.svg` | Fixed versions of the mark |
| `brand-sheet.html`, `.png` | Overview of all of the above |

**Changed on 2026-11-06 at the owner's request:** the teal Converge logo didn't fit the app, which is
blue. The new logo is called Pulse: a heartbeat line runs through the O of One and ends in a node, so it
reads as a network being watched, in one view.

**Changed again on 2026-11-06 at the owner's request:** NOCOne is the same brand as pingomni.com, so the
whole app and the Pulse logo now use the PingOmni teal and neutrals below instead of blue.

Construction: 64-unit grid, stroke width 5, round ends. The ring is r=19 at 30–35% opacity, the
pulse is `M6 33H19L25 22L33 44L39 33H50`, and the node is r=4.5 at x=55, y=33. Don't use a letter
as the logo. Keep clear space of at least the node's diameter around it. The wordmark letters are
outlined from Liberation Sans Bold, so no font is needed to view it.

| Logo color | Light | Dark |
|---|---|---|
| Tile | `#0D7F78` to `#155E75` | same |
| Node, "One" | `#0D7F78` | `#2DD4BF` |
| Node on the teal tile | `#5EEAD4` | `#5EEAD4` |
| Mark and "NOC" | `#1D2530` | `#EEF1F5` |

## PingOmni family colors

The app uses these, as do the website and the other products. Taken from the RadiusOne live demo and the PingOmni site on 2026-11-02. They match `dnsone-brand-colors.txt`.

| Role | Light | Dark |
|---|---|---|
| Brand, links, active tab | `#0D7F78` | `#2DD4BF` |
| Brand hover | `#0A6A64` | `#5EEAD4` |
| Button fill | `#0D7F78` | `#0F766E` |
| Tint | `#E6F6F4` | `rgba(45,212,191,.14)` |
| Border | `#B3E3DD` | `rgba(45,212,191,.40)` |
| Logo gradient | `#0D7F78` to `#155E75` | same |
| Logo node | `#0D9488` | `#2DD4BF` |
| Page | `#F3F4F6` | `#0F1318` |
| Card | `#FFFFFF` | `#171C23` |
| Line | `#E3E6EB` | `#2A313B` |
| Heading | `#0F141A` | `#EEF1F5` |
| Secondary text | `#525D6B` | `#A3ADBB` |
| Top bar (both modes) | `#151B24` | `#151B24` |

### Chart colors

The brand teals fail the chart color checks: `#0D7F78` looks too gray as a thin line, and `#2DD4BF` is too
bright on dark cards. Charts therefore use nearby teals. These passed the color-blindness and contrast validator.

| Series | Light | Dark |
|---|---|---|
| 1 Teal | `#0D9488` | `#14A899` |
| 2 Orange | `#EB6834` | `#D95926` |
| 3 Violet | `#6250D6` | `#9085E9` |

### Status

Only for state, and always with an icon and a label. The family has three levels; NOCOne needs four,
so `Warning` is the family's amber text color, and `Serious` is its amber fill.

| State | Light | Dark |
|---|---|---|
| Good | `#16A34A` | `#22A05A` |
| Warning | `#EAB55A` | `#EAB55A` |
| Serious | `#D97706` | `#D97706` |
| Critical | `#C8281D` | `#C9372C` |
