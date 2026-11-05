// Subnet arithmetic for the calculator. BigInt, because IPv6 doesn't fit in a number.

export interface Calculated {
  family: 4 | 6
  address: string
  prefix: number
  network: string
  last: string
  firstHost: string
  lastHost: string
  netmask: string | null
  wildcard: string | null
  broadcast: string | null
  total: bigint
  usable: bigint
  kind: string
}

export function parseIPv4(text: string): bigint | null {
  const parts = text.split('.')
  if (parts.length !== 4 || parts.some(p => !/^\d{1,3}$/.test(p) || Number(p) > 255)) return null
  return parts.reduce((sum, p) => sum * 256n + BigInt(p), 0n)
}

export function parseIPv6(text: string): bigint | null {
  if (!/^[0-9a-fA-F:.]+$/.test(text) || (text.match(/::/g) ?? []).length > 1) return null
  let source = text
  const lastColon = source.lastIndexOf(':')
  if (source.includes('.')) {
    const v4 = parseIPv4(source.slice(lastColon + 1))
    if (v4 === null) return null
    source = `${source.slice(0, lastColon + 1)}${(v4 >> 16n).toString(16)}:${(v4 & 0xffffn).toString(16)}`
  }
  const [head, tail] = source.split('::') as [string, string | undefined]
  const headParts = head ? head.split(':') : []
  const tailParts = tail ? tail.split(':') : []
  const missing = 8 - headParts.length - tailParts.length
  if (source.includes('::') ? missing < 1 : missing !== 0) return null
  const groups = [...headParts, ...Array<string>(Math.max(0, missing)).fill('0'), ...tailParts]
  if (groups.some(g => !/^[0-9a-fA-F]{1,4}$/.test(g))) return null
  return groups.reduce((sum, g) => sum * 65536n + BigInt(`0x${g}`), 0n)
}

export function formatIPv4(n: bigint): string {
  return [24n, 16n, 8n, 0n].map(shift => ((n >> shift) & 255n).toString()).join('.')
}

// The shortest form: the longest run of zero groups becomes ::.
export function formatIPv6(n: bigint): string {
  const groups = [112n, 96n, 80n, 64n, 48n, 32n, 16n, 0n].map(shift => (n >> shift) & 0xffffn)
  let bestStart = -1
  let bestLength = 0
  for (let i = 0; i < 8;) {
    if (groups[i] !== 0n) { i++; continue }
    let end = i
    while (end < 8 && groups[end] === 0n) end++
    if (end - i > bestLength && end - i >= 2) { bestStart = i; bestLength = end - i }
    i = end
  }
  const text = (from: number, to: number) => groups.slice(from, to).map(g => g.toString(16)).join(':')
  return bestStart < 0 ? text(0, 8) : `${text(0, bestStart)}::${text(bestStart + bestLength, 8)}`
}

const inRange = (n: bigint, base: string, bits: number) => {
  const shift = BigInt(32 - bits)
  return (n >> shift) === ((parseIPv4(base) as bigint) >> shift)
}

function kindOfIPv4(n: bigint): string {
  if (inRange(n, '10.0.0.0', 8) || inRange(n, '172.16.0.0', 12) || inRange(n, '192.168.0.0', 16)) return 'Private'
  if (inRange(n, '100.64.0.0', 10)) return 'Carrier-grade NAT'
  if (inRange(n, '127.0.0.0', 8)) return 'Loopback'
  if (inRange(n, '169.254.0.0', 16)) return 'Link-local'
  if (inRange(n, '224.0.0.0', 4)) return 'Multicast'
  if (inRange(n, '192.0.2.0', 24) || inRange(n, '198.51.100.0', 24) || inRange(n, '203.0.113.0', 24)) return 'Documentation'
  return 'Public'
}

function kindOfIPv6(n: bigint): string {
  const top = n >> 112n
  if (n === 1n) return 'Loopback'
  if ((top & 0xfe00n) === 0xfc00n) return 'Unique local'
  if ((top & 0xffc0n) === 0xfe80n) return 'Link-local'
  if ((top & 0xff00n) === 0xff00n) return 'Multicast'
  if (top === 0x2001n && ((n >> 96n) & 0xffffn) === 0xdb8n) return 'Documentation'
  return 'Global'
}

export function calculate(input: string): Calculated | null {
  const [address, bitsText] = input.trim().split('/')
  const family: 4 | 6 = address.includes(':') ? 6 : 4
  const value = family === 4 ? parseIPv4(address) : parseIPv6(address)
  const width = family === 4 ? 32 : 128
  const prefix = bitsText === undefined ? width : /^\d{1,3}$/.test(bitsText) ? Number(bitsText) : -1
  if (value === null || prefix < 0 || prefix > width) return null
  const format = family === 4 ? formatIPv4 : formatIPv6
  const host = BigInt(width - prefix)
  const hostMask = (1n << host) - 1n
  const all = (1n << BigInt(width)) - 1n
  const network = value & (all ^ hostMask)
  const last = network | hostMask
  const reserved = family === 4 && prefix <= 30
  return {
    family,
    address: format(value),
    prefix,
    network: format(network),
    last: format(last),
    firstHost: format(reserved ? network + 1n : network),
    lastHost: format(reserved ? last - 1n : last),
    netmask: family === 4 ? formatIPv4(all ^ hostMask) : null,
    wildcard: family === 4 ? formatIPv4(hostMask) : null,
    broadcast: reserved ? format(last) : null,
    total: 1n << host,
    usable: reserved ? (1n << host) - 2n : 1n << host,
    kind: family === 4 ? kindOfIPv4(value) : kindOfIPv6(value),
  }
}

// Divides a subnet into equal smaller ones, showing at most limit of them.
export function split(input: string, newPrefix: number, limit = 256): { subnets: string[]; total: bigint } | null {
  const c = calculate(input)
  const width = c?.family === 4 ? 32 : 128
  if (!c || newPrefix <= c.prefix || newPrefix > width) return null
  const start = (c.family === 4 ? parseIPv4(c.network) : parseIPv6(c.network)) as bigint
  const format = c.family === 4 ? formatIPv4 : formatIPv6
  const step = 1n << BigInt(width - newPrefix)
  const total = 1n << BigInt(newPrefix - c.prefix)
  const subnets: string[] = []
  for (let i = 0n; i < total && i < BigInt(limit); i++) subnets.push(`${format(start + i * step)}/${newPrefix}`)
  return { subnets, total }
}

// Every usable address of a small IPv4 subnet, for drawing its map.
export function hostsOf(cidr: string, limit = 1024): string[] | null {
  const c = calculate(cidr)
  if (!c || c.family !== 4 || c.total > BigInt(limit)) return null
  const out: string[] = []
  const last = parseIPv4(c.lastHost) as bigint
  for (let n = parseIPv4(c.firstHost) as bigint; n <= last; n++) out.push(formatIPv4(n))
  return out
}
