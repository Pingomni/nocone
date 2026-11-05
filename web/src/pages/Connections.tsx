import { useQuery } from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'
import { Card, Meter, Status, Tile, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { bits, count, speed } from '../lib/format'
import { portPath } from '../lib/ports'

interface Connection {
  port_id: string
  device_id: string
  device_name: string
  port_name: string
  role: 'customer' | 'uplink' | 'exchange' | 'transit' | 'peering' | 'core' | 'server'
  name: string
  circuit: string
  note: string
  tags: string[]
  contract_bps: number
  speed_bps: number
  admin_up: boolean
  oper_up: boolean
  in_bps: number
  out_bps: number
}

const ROLES = [
  { key: 'customer', label: 'Customers' },
  { key: 'uplink', label: 'Uplink', prefix: 'UPLINK:' },
  { key: 'exchange', label: 'Exchange', prefix: 'EX:' },
  { key: 'transit', label: 'Transit' },
  { key: 'peering', label: 'Peering' },
  { key: 'core', label: 'Core links' },
  { key: 'server', label: 'Servers' },
] as { key: Connection['role']; label: string; prefix?: string }[]

// The traffic through both a port and its sub-interface is the same traffic, so it counts once.
function countsOnce(c: Connection, shown: Connection[]) {
  return !shown.some(o => o.device_id === c.device_id && o.port_id !== c.port_id && c.port_name.startsWith(`${o.port_name}.`))
}

// Use is measured against what was agreed, where the description gives it, or else the port's speed.
function portUse(c: Connection) {
  const limit = c.contract_bps || c.speed_bps
  return limit > 0 ? (Math.max(c.in_bps, c.out_bps) / limit) * 100 : null
}

function state(c: Connection) {
  if (!c.admin_up) return <Status kind="off">Disabled</Status>
  return c.oper_up ? <Status kind="good">Up</Status> : <Status kind="critical">Down</Status>
}

export function Connections() {
  usePageTitle('Connections')
  const list = useQuery({ queryKey: ['connections'], queryFn: () => api.get<Connection[]>('/connections'), refetchInterval: 30_000 })
  const [params] = useSearchParams()
  const [role, setRole] = useState(params.get('role'))
  const [query, setQuery] = useState('')
  const rows = list.data ?? []
  // Uplink and Exchange stay on the list when empty, to say how to fill them.
  const available = ROLES.filter(r => r.prefix || rows.some(c => c.role === r.key))
  const active = role && available.some(r => r.key === role) ? role : available[0]?.key
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase()
    return rows
      .filter(c => c.role === active)
      .filter(c => !q || [c.name, c.circuit, c.note, c.device_name, c.port_name].some(text => text.toLowerCase().includes(q)))
      .sort((a, b) => a.name.localeCompare(b.name))
  }, [rows, active, query])
  const down = shown.filter(c => c.admin_up && !c.oper_up).length
  const counted = shown.filter(c => countsOnce(c, shown))
  const inTotal = counted.reduce((sum, c) => sum + c.in_bps, 0)
  const outTotal = counted.reduce((sum, c) => sum + c.out_bps, 0)
  const prefix = ROLES.find(r => r.key === active)?.prefix
  return (
    <>
      <div className="head"><h1>Connections<span className="sub">Customers, uplinks, exchanges, transit, peering and core links, read from port descriptions.</span></h1></div>
      {list.isPending && <p role="status" className="loading">Loading…</p>}
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {list.data && rows.length === 0 && (
        <Card title="Describe your ports to fill this page">
          <p>Set a port's description on the device like this, and it appears here at its next poll:</p>
          <pre className="config-text">Cust: Acme Corp [100M] {'{C-1042}'} (Rack 7){'\n'}Uplink: Example Carrier [10G]{'\n'}EX: City IX{'\n'}Transit: Example Carrier [10G]{'\n'}Peer: City IX{'\n'}Core: Link to site B{'\n'}Server: Mail 1</pre>
          <p className="dim" style={{ marginTop: 10 }}>The role and name are all that's needed. [100M] is the agreed speed, used to work out how full it is. {'{…}'} is a circuit ID, and (…) is a note.</p>
        </Card>
      )}
      {rows.length > 0 && (
        <>
          <div className="filter-bar">
            <div className="segmented" role="group" aria-label="Role">
              {available.map(r => <button type="button" key={r.key} aria-pressed={r.key === active} onClick={() => setRole(r.key)}>{r.label} <span>{count(rows.filter(c => c.role === r.key).length)}</span></button>)}
            </div>
            <input className="input compact filter-search" type="search" aria-label="Search connections" placeholder="Name, circuit, device or port" value={query} onChange={e => setQuery(e.target.value)} />
          </div>
          <div className="grid" style={{ marginBottom: 14 }}>
            <Tile className="s4" label="Connections" value={count(shown.length)} detail={down ? `${count(down)} down` : 'None down'} />
            <Tile className="s4" label="Inbound now" value={bits(inTotal)} detail="All shown" />
            <Tile className="s4" label="Outbound now" value={bits(outTotal)} detail="All shown" />
          </div>
          <section className="panel">
            {shown.length === 0 ? <p className="dim">{query.trim() || !prefix ? 'Nothing matches that.' : <>No ports yet. Start a port's description with <code>{prefix}</code> on the device, for example <code>{prefix} Example Carrier [10G]</code>, and it appears here at its next poll.</>}</p> : (
              <div className="tbl">
                <table>
                  <thead><tr><th>Name</th><th>Status</th><th>Device and port</th><th>Circuit</th><th className="num">In</th><th className="num">Out</th><th className="num">Agreed</th><th className="num">Use</th><th /></tr></thead>
                  <tbody>
                    {shown.map(c => {
                      const percent = portUse(c)
                      return (
                        <tr key={c.port_id}>
                          <td><Link className="port-name" to={portPath(c.device_id, c.port_id)}>{c.name}</Link>{(c.note || c.tags.length > 0) && <span className="port-alias">{[c.note, ...c.tags].filter(Boolean).join(' · ')}</span>}</td>
                          <td>{state(c)}</td>
                          <td className="nw">{c.device_name} <span className="mono dim">{c.port_name}</span></td>
                          <td className="mono">{c.circuit || '–'}</td>
                          <td className="num nw">{bits(c.in_bps)}</td>
                          <td className="num nw">{bits(c.out_bps)}</td>
                          <td className="num nw">{c.contract_bps ? speed(c.contract_bps) : '–'}</td>
                          <td className="num">{percent == null ? '–' : `${percent.toFixed(0)}%`}</td>
                          <td style={{ width: 110 }}>{percent != null && <Meter percent={percent} />}</td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </section>
        </>
      )}
    </>
  )
}
