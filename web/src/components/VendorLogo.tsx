import { useContext, useLayoutEffect, useRef, useState } from 'react'
import { PROFILE_LOGOS, VENDOR_LOGOS } from '../lib/vendorLogos'
import { ThemeContext } from '../theme'

interface Identity {
  vendor?: string
  profile_id?: string
  /** A profile can cover more than one product, so the description can narrow it down. */
  sys_descr?: string
}

// Room for a wordmark, which is wider than it is tall, beside a square mark at the same height.
const WIDTH_RATIO = 2
const TILE_MAX_WIDTH = 84

// Logos by the brand's name, for a device whose profile is for a kind of equipment, not a maker: a
// tape library says who made it, and so gets that maker's logo.
const plain = (text: string) => text.toLowerCase().replace(/[^a-z0-9]/g, '')
const BY_NAME = new Map(Object.entries(VENDOR_LOGOS).flatMap(([slug, logo]) => [[slug, slug], [plain(logo.title), slug]] as [string, string][]))

function slugFor({ profile_id, sys_descr, vendor }: Identity): string | undefined {
  if (profile_id === 'freebsd' && sys_descr?.toLowerCase().includes('pfsense')) return 'pfsense'
  const known = profile_id ? PROFILE_LOGOS[profile_id] : undefined
  if (known || !vendor) return known
  // The whole name, or its first word: "Dell Inc." is Dell.
  return BY_NAME.get(plain(vendor)) ?? BY_NAME.get(plain(vendor.trim().split(/[\s,]+/)[0]))
}

// Logos often fill only part of their square canvas, so each is cropped to its real shape, once.
const cropped = new Map<string, string>()

// The brand's logo, drawn from the copy kept in the app. A brand without one gets its initial, and
// a device nothing is known about gets nothing.
export function VendorLogo({ identity, size = 18, withInitial = false, decorative = true, tile = false }: { identity: Identity; size?: number; withInitial?: boolean; decorative?: boolean; tile?: boolean }) {
  const theme = useContext(ThemeContext)
  const slug = slugFor(identity) ?? ''
  const logo = VENDOR_LOGOS[slug]
  const shape = useRef<SVGPathElement>(null)
  const [viewBox, setViewBox] = useState<string | undefined>(() => cropped.get(slug))
  useLayoutEffect(() => {
    if (!logo || !shape.current) return
    let box = cropped.get(slug)
    if (!box) {
      const { x, y, width, height } = shape.current.getBBox()
      if (width <= 0 || height <= 0) return
      box = `${x} ${y} ${width} ${height}`
      cropped.set(slug, box)
    }
    setViewBox(box)
  }, [logo, slug])
  if (!logo) {
    const initial = identity.vendor?.trim().charAt(0).toUpperCase()
    if (!withInitial || !initial) return null
    if (tile) return <span className="logo-tile logo-tile-initial" aria-hidden="true">{initial}</span>
    return <span className="vendor-slot" style={{ width: size * WIDTH_RATIO, height: size }}><span className="vendor-initial" style={{ width: size, height: size, fontSize: size * 0.6 }} aria-hidden="true">{initial}</span></span>
  }
  const color = theme === 'dark' ? logo.dark : logo.light
  if (tile) {
    // Follows the logo's own shape: as tall as it can be, until it reaches the widest a wordmark may go.
    const [, , boxWidth, boxHeight] = (viewBox ?? logo.viewBox).split(' ').map(Number)
    const ratio = boxWidth / boxHeight
    const width = Math.min(size * ratio, TILE_MAX_WIDTH)
    return (
      <span className="logo-tile">
        <svg viewBox={viewBox ?? logo.viewBox} width={width} height={width / ratio} fill={color ?? 'var(--ink)'} role="img" aria-label={logo.title}>
          <path ref={shape} d={logo.d} fillRule={logo.evenodd ? 'evenodd' : undefined} />
        </svg>
      </span>
    )
  }
  return (
    <span className="vendor-slot" style={{ width: size * WIDTH_RATIO, height: size }}>
      <svg className="vendor-logo" viewBox={viewBox ?? logo.viewBox} width={size * WIDTH_RATIO} height={size} preserveAspectRatio="xMinYMid meet" fill={color ?? 'var(--ink)'} role={decorative ? undefined : 'img'} aria-hidden={decorative ? true : undefined} aria-label={decorative ? undefined : logo.title}>
        <path ref={shape} d={logo.d} fillRule={logo.evenodd ? 'evenodd' : undefined} />
      </svg>
    </span>
  )
}
