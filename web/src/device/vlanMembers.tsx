import { Link } from 'react-router-dom'
import type { Entity, Port } from '../lib/types'
import { attr, type Column } from './AttrTable'

// Which interfaces carry a VLAN or bridge domain. A device says which ports a VLAN is on. Where a
// port has a sub-interface numbered for the VLAN, such as ae10.712 for "BD712", that sub-interface
// is the one in it, and its description says what the VLAN is for.
export function vlanInterfaces(vlan: Entity, ports: Port[]): Port[] {
  const id = Number(attr(vlan, ['vlan']))
  if (!Number.isFinite(id) || id <= 0) return []
  const numbers = new Set([String(id), ...(attr(vlan, ['name']).match(/\d+/g) ?? [])])
  const out: Port[] = []
  for (const member of ports.filter(p => p.vlans?.some(v => v.id === id))) {
    const units = ports.filter(p => p.name.startsWith(`${member.name}.`) && numbers.has(p.name.slice(member.name.length + 1)))
    out.push(...(units.length ? units : [member]))
  }
  return out.sort((a, b) => Number(Boolean(b.alias)) - Number(Boolean(a.alias)) || a.name.localeCompare(b.name, undefined, { numeric: true }))
}

/** Columns for a device's VLANs: its number, its name, and what carries it with each interface's description. */
export function vlanColumns(deviceId: string, ports: Port[]): Column[] {
  return [
    { label: 'VLAN', keys: ['vlan'] },
    { label: 'Name', keys: ['name'] },
    {
      label: 'Carried by',
      text: e => vlanInterfaces(e, ports).map(p => `${p.name} ${p.alias}`).join(' '),
      render: e => {
        const list = vlanInterfaces(e, ports)
        if (list.length === 0) return <span className="dim">–</span>
        return (
          <ul className="vlan-carriers">
            {list.map(p => <li key={p.id}><Link to={`/devices/${deviceId}/ports/${p.id}`}>{p.name}</Link>{p.alias && <span>{p.alias}</span>}</li>)}
          </ul>
        )
      },
    },
  ]
}
