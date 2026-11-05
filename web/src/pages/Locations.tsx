import { useQuery } from '@tanstack/react-query'
import { Fragment, useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { DeviceStatus, usePageTitle } from '../components/ui'
import { VendorLogo } from '../components/VendorLogo'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { deviceName, type Device } from '../lib/types'

const NONE = 'No location set'

// Locations come from each device's own SNMP location, so fixing a name on the device fixes it here.
export function Locations() {
  usePageTitle('Locations')
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices?limit=5000'), refetchInterval: 30_000 })
  const [open, setOpen] = useState<string | null>(null)
  const groups = useMemo(() => {
    const map = new Map<string, Device[]>()
    for (const d of devices.data ?? []) {
      const name = d.sys_location.trim() || NONE
      map.set(name, [...(map.get(name) ?? []), d])
    }
    return [...map.entries()]
      .map(([name, list]) => ({ name, list, down: list.filter(d => d.status === 'down' || d.status === 'snmp_down').length, portsUp: list.reduce((s, d) => s + d.ports_up, 0), portsTotal: list.reduce((s, d) => s + d.ports_total, 0) }))
      // Problems first, and devices with no location last.
      .sort((a, b) => Number(a.name === NONE) - Number(b.name === NONE) || b.down - a.down || a.name.localeCompare(b.name))
  }, [devices.data])
  return (
    <>
      <div className="head"><h1>Locations<span className="sub">Taken from each device's SNMP location. Problems first.</span></h1></div>
      {devices.isPending && <p role="status" className="loading">Loading…</p>}
      {devices.isError && <div className="notice" role="alert">{devices.error.message}</div>}
      {devices.data?.length === 0 && <p className="dim">No devices yet.</p>}
      {groups.length > 0 && (
        <section className="panel">
          <div className="tbl">
            <table>
              <thead><tr><th>Location</th><th className="num">Devices</th><th className="num">Down</th><th className="num">Ports up</th></tr></thead>
              <tbody>
                {groups.map(g => (
                  <Fragment key={g.name}>
                    <tr>
                      <td><button type="button" className="link port-name" aria-expanded={open === g.name} onClick={() => setOpen(open === g.name ? null : g.name)}>{g.name}</button></td>
                      <td className="num">{count(g.list.length)}</td>
                      <td className="num">{g.down > 0 ? <strong style={{ color: 'var(--danger)' }}>{count(g.down)}</strong> : 0}</td>
                      <td className="num">{count(g.portsUp)} / {count(g.portsTotal)}</td>
                    </tr>
                    {open === g.name && g.list.map(d => (
                      <tr key={d.id} className="location-device">
                        <td><span className="vendor-cell"><VendorLogo identity={d} size={14} withInitial /><Link to={`/devices/${d.id}`}>{deviceName(d)}</Link></span></td>
                        <td colSpan={2}><DeviceStatus device={d} /></td>
                        <td className="num">{count(d.ports_up)} / {count(d.ports_total)}</td>
                      </tr>
                    ))}
                  </Fragment>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  )
}
