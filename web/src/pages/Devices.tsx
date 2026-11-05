import { VendorLogo } from '../components/VendorLogo'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { DeviceStatus, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count, duration } from '../lib/format'
import { deviceName, type Device } from '../lib/types'

export function Devices({ canWrite }: { canWrite: boolean }) {
  usePageTitle('Devices')
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices'), refetchInterval: 15_000 })
  return (
    <>
      <div className="head">
        <h1>Devices{devices.data && <span className="sub">{count(devices.data.length)} monitored</span>}</h1>
        <Link className="btn" to="/profiles">Device support</Link>
        {canWrite && <Link className="btn" to="/devices/discover">Discover</Link>}
        {canWrite && <Link className="btn primary" to="/devices/new">Add device</Link>}
      </div>
      {devices.isPending && <p role="status" className="loading">Loading…</p>}
      {devices.isError && <div className="notice" role="alert">{devices.error.message}</div>}
      {devices.data?.length === 0 && (
        <div className="card empty"><h2>No devices yet</h2><p>Add a router or switch to start monitoring.</p></div>
      )}
      {!!devices.data?.length && (
        <section className="card">
          <div className="tbl">
            <table>
              <thead><tr><th>Device</th><th>Status</th><th>Address</th><th>Type</th><th>Location</th><th className="num">Ports up</th><th className="num">CPU</th><th className="num">Uptime</th><th className="num">Last poll</th></tr></thead>
              <tbody>
                {devices.data.map(d => (
                  <tr key={d.id} className="row-link">
                    <td><Link to={`/devices/${d.id}`}>{deviceName(d)}</Link></td>
                    <td><DeviceStatus device={d} /></td>
                    <td className="mono nw">{d.host}{d.port !== 161 && `:${d.port}`}</td>
                    <td className="dim nw"><span className="vendor-cell"><VendorLogo identity={d} size={16} withInitial />{d.vendor || (d.snmp_version === 'none' ? 'Ping only' : '–')}</span></td>
                    <td className="dim">{d.sys_location || '–'}</td>
                    <td className="num">{count(d.ports_up)} / {count(d.ports_total)}</td>
                    <td className="num">{d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`}</td>
                    <td className="num nw">{d.status === 'up' && d.snmp_version !== 'none' ? duration(d.uptime_s) : '–'}</td>
                    <td className="num nw">{ago(d.last_polled_at)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </>
  )
}
