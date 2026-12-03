// How this installation presents itself: its product name, logo, accent colour, a note on the
// sign-in page and a help link. It is read once, before the first render, so no page ever shows
// one name and then another. With nothing set, it is NOCOne.

export interface Brand {
  name: string
  custom: boolean
  accent: string
  login_note: string
  support_url: string
  has_logo: boolean
  version: number
}

export const DEFAULT_BRAND: Brand = { name: 'NOCOne', custom: false, accent: '', login_note: '', support_url: '', has_logo: false, version: 0 }

let brand: Brand = DEFAULT_BRAND

export const getBrand = () => brand
/** The product name, for sentences and titles. */
export const brandName = () => brand.name
export const logoUrl = (b: Brand = brand) => (b.has_logo ? `/api/v1/branding/logo?v=${b.version}` : '')

type RGB = [number, number, number]

const parse = (hex: string): RGB => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16)) as RGB
const toHex = (c: RGB) => `#${c.map(v => Math.round(Math.min(255, Math.max(0, v))).toString(16).padStart(2, '0')).join('')}`
const mix = (a: RGB, b: RGB, t: number): RGB => a.map((v, i) => v + (b[i] - v) * t) as RGB

function luminance(c: RGB) {
  const [r, g, b] = c.map(v => {
    const s = v / 255
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

export function contrast(a: string, b: string) {
  const [hi, lo] = [luminance(parse(a)), luminance(parse(b))].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

// Moves a colour toward black or white until it reads against a background.
function readable(colour: string, against: string, toward: RGB, want = 4.5) {
  let c = parse(colour)
  for (let i = 0; i < 40 && contrast(toHex(c), against) < want; i++) c = mix(c, toward, 0.06)
  return toHex(c)
}

/** The interface colours that follow from one accent, for the light and dark themes. */
export function accentTheme(accent: string) {
  const black: RGB = [0, 0, 0]
  const white: RGB = [255, 255, 255]
  // Buttons carry white text, and links sit on white, so the light accent must read against both.
  const solid = readable(accent, '#FFFFFF', black)
  const [r, g, b] = parse(accent)
  const bright = readable(accent, '#171C23', white)
  const [br, bg, bb] = parse(bright)
  return {
    light: { '--accent': solid, '--accent-solid': solid, '--accent-solid-hover': toHex(mix(parse(solid), black, 0.14)), '--accent-wash': toHex(mix(parse(solid), white, 0.9)), '--accent-ring': `rgba(${r},${g},${b},.28)` },
    dark: { '--accent': bright, '--accent-solid': solid, '--accent-solid-hover': toHex(mix(parse(solid), white, 0.12)), '--accent-wash': `rgba(${br},${bg},${bb},.14)`, '--accent-ring': `rgba(${br},${bg},${bb},.35)` },
  }
}

const HEX = /^#[0-9a-f]{6}$/i

/** Makes a brand the one in use: its colours, the browser tab's icon and name. */
export function applyBrand(next: Brand) {
  brand = { ...DEFAULT_BRAND, ...next, name: next.name || DEFAULT_BRAND.name }
  let style = document.getElementById('brand-colours')
  if (HEX.test(brand.accent)) {
    const theme = accentTheme(brand.accent)
    const block = (vars: Record<string, string>) => Object.entries(vars).map(([k, v]) => `${k}:${v}`).join(';')
    if (!style) {
      style = document.createElement('style')
      style.id = 'brand-colours'
      document.head.appendChild(style)
    }
    style.textContent = `:root{${block(theme.light)}}:root[data-theme="dark"]{${block(theme.dark)}}`
  } else {
    style?.remove()
  }
  if (brand.custom || brand.has_logo) {
    // A new element, not a new address on the old one: some browsers keep the first icon otherwise.
    if (brand.has_logo) {
      for (const rel of ['icon', 'apple-touch-icon']) {
        document.querySelectorAll(`link[rel="${rel}"]`).forEach(el => el.remove())
        const link = document.createElement('link')
        link.rel = rel
        link.href = logoUrl()
        document.head.appendChild(link)
      }
    }
    if (document.title === DEFAULT_BRAND.name) document.title = brand.name
  }
}

/** Reads the brand from the server. A server that doesn't answer leaves the default. */
export async function loadBrand() {
  try {
    const res = await fetch('/api/v1/branding', { signal: AbortSignal.timeout(4000), credentials: 'same-origin' })
    if (res.ok) applyBrand(await res.json())
  } catch {
    // The default brand is used.
  }
}
