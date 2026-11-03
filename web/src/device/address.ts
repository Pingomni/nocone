export type AddressType = 'Public' | 'Private' | 'Shared' | 'Link-local' | 'Loopback' | 'Multicast' | 'Unique local' | 'Global' | 'Unknown'

// What kind of address this is, from the ranges set aside in RFC 1918, 6598, 3927, 4193 and 4291.
export function addressType(address: string): AddressType {
  const text = address.trim().toLowerCase().split('/')[0]
  if (text.includes(':')) {
    if (text === '::1') return 'Loopback'
    if (/^fe[89ab]/.test(text)) return 'Link-local'
    if (/^f[cd]/.test(text)) return 'Unique local'
    if (text.startsWith('ff')) return 'Multicast'
    return /^[0-9a-f:.]+$/.test(text) ? 'Global' : 'Unknown'
  }
  const parts = text.split('.').map(Number)
  if (parts.length !== 4 || parts.some(p => !Number.isInteger(p) || p < 0 || p > 255)) return 'Unknown'
  const [a, b] = parts
  if (a === 127) return 'Loopback'
  if (a === 169 && b === 254) return 'Link-local'
  if (a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168)) return 'Private'
  if (a === 100 && b >= 64 && b <= 127) return 'Shared'
  if (a >= 224 && a <= 239) return 'Multicast'
  return 'Public'
}
