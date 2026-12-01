#!/usr/bin/env python3
"""Turns brand/vendors/*.svg into web/src/lib/vendorLogos.ts, and brand/apps/*.svg into web/src/lib/appLogos.ts. Only path shapes are carried over, and a file
holding anything else is refused, so a logo can never bring a script or an outside reference into the app.
It also picks a color for each theme, using the brand's own where it can be seen against the page."""
import json, pathlib, re, sys
import xml.etree.ElementTree as ET

ROOT = pathlib.Path(__file__).resolve().parent.parent
SVG = '{http://www.w3.org/2000/svg}'
ALLOWED = {SVG + 'svg', SVG + 'title', SVG + 'path'}
PATH = re.compile(r'^[MmLlHhVvCcSsQqTtAaZz0-9eE.,+\- \n]+$')
SURFACES = {'light': 'ffffff', 'dark': '171c23'}
MIN_CONTRAST = 3  # WCAG 1.4.11 for graphics


def luminance(hex_color):
    parts = [int(hex_color[i:i + 2], 16) / 255 for i in (0, 2, 4)]
    r, g, b = [c / 12.92 if c <= 0.03928 else ((c + 0.055) / 1.055) ** 2.4 for c in parts]
    return 0.2126 * r + 0.7152 * g + 0.0722 * b


def contrast(a, b):
    high, low = sorted((luminance(a), luminance(b)), reverse=True)
    return (high + 0.05) / (low + 0.05)


def load(folder, listing):
    DIR = ROOT / 'brand' / folder
    vendors = json.loads((DIR / listing).read_text())
    logos, profiles = {}, {}
    for slug, info in sorted(vendors.items()):
        root = ET.parse(DIR / f'{slug}.svg').getroot()
        extra = {node.tag for node in root.iter()} - ALLOWED
        if extra:
            sys.exit(f'{slug}.svg holds something other than paths: {sorted(extra)}')
        box = root.get('viewBox', '')
        if not re.fullmatch(r'[0-9. -]+', box):
            sys.exit(f'{slug}.svg has an unusable viewBox: {box!r}')
        shapes = [node.get('d', '') for node in root.iter(SVG + 'path')]
        if not shapes or not all(PATH.fullmatch(d) for d in shapes):
            sys.exit(f'{slug}.svg has an unusable path')
        hex_color = info['hex'].lower()
        if not re.fullmatch(r'[0-9a-f]{6}', hex_color):
            sys.exit(f'{slug}: bad color {hex_color}')
        # A brand color that would vanish against the page gives way to the text color.
        colors = {theme: (f'#{hex_color}' if contrast(hex_color, surface) >= MIN_CONTRAST else None) for theme, surface in SURFACES.items()}
        logos[slug] = {'title': info['title'], 'viewBox': box, 'd': ' '.join(shapes), 'light': colors['light'], 'dark': colors['dark']}
        if info.get('evenodd'):
            # Shapes laid over another one cut a hole in it, as white parts of the original do.
            logos[slug]['evenodd'] = True
        for profile in info['profiles']:
            if profile in profiles:
                sys.exit(f'profile {profile} has two logos')
            profiles[profile] = slug


    return logos, profiles


logos, profiles = load('vendors', 'vendors.json')
apps, _ = load('apps', 'apps.json')
out = ['// Written by scripts/gen-vendor-logos.py from brand/vendors. Change the files there and run it again.', '',
       'export interface VendorLogoData {', '  title: string', '  viewBox: string', '  d: string',
       '  /** The color in each theme. Null means the text color, because the brand\'s can\'t be seen against the page. */',
       '  light: string | null', '  dark: string | null',
       '  /** Shapes inside another shape are holes in it. */', '  evenodd?: boolean', '}', '',
       f'export const VENDOR_LOGOS: Record<string, VendorLogoData> = {json.dumps(logos, indent=2, ensure_ascii=False)}', '',
       f'export const PROFILE_LOGOS: Record<string, string> = {json.dumps(profiles, indent=2, sort_keys=True)}', '']
(ROOT / 'web' / 'src' / 'lib' / 'vendorLogos.ts').write_text('\n'.join(out))
(ROOT / 'web' / 'src' / 'lib' / 'appLogos.ts').write_text('\n'.join([
    '// Written by scripts/gen-vendor-logos.py from brand/apps. Change the files there and run it again.', '',
    "import type { VendorLogoData } from './vendorLogos'", '',
    f'export const APP_LOGOS: Record<string, VendorLogoData> = {json.dumps(apps, indent=2, ensure_ascii=False)}', '']))
print(f'{len(logos)} logos, {len(profiles)} profiles, {len(apps)} app logos')
for slug, logo in logos.items():
    if logo['light'] is None or logo['dark'] is None:
        print(f"  {slug}: text color in {'light' if logo['light'] is None else 'dark'} mode")
