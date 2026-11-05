import { VendorLogo } from '../components/VendorLogo'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { DataTable } from '../components/DataTable'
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
        <div className="card empty"><h2>No devices yet</h2><p>Add a router or switch to start monitoring.</p>{canWrite && <Link className="btn primary" to="/devices/new">Add your first device</Link>}</div>
      )}
      {!!devices.data?.length && (
        <section className="card">
          <DataTable id="devices" exportName="devices" rows={devices.data} rowKey={d => d.id} rowClass={() => 'row-link'} defaultSort="status" columns={[
            { key: 'name', label: 'Device', fixed: true, value: deviceName, render: d => <Link to={`/devices/${d.id}`}>{deviceName(d)}</Link> },
            // Trouble sorts first.
            { key: 'status', label: 'Status', value: d => d.status, sortBy: d => (d.status === 'up' ? `9${d.status}` : `0${d.status}`), render: d => <DeviceStatus device={d} /> },
            { key: 'host', label: 'Address', nowrap: true, className: 'mono', value: d => (d.port !== 161 ? `${d.host}:${d.port}` : d.host) },
            { key: 'type', label: 'Type', nowrap: true, value: d => d.vendor || (d.snmp_version === 'none' ? 'Ping only' : ''), render: d => <span className="vendor-cell dim"><VendorLogo identity={d} size={16} withInitial />{d.vendor || (d.snmp_version === 'none' ? 'Ping only' : '–')}</span> },
            { key: 'location', label: 'Location', value: d => d.sys_location, render: d => <span className="dim">{d.sys_location || '–'}</span> },
            { key: 'ports', label: 'Ports up', num: true, value: d => d.ports_up, render: d => `${count(d.ports_up)} / ${count(d.ports_total)}` },
            { key: 'cpu', label: 'CPU', num: true, value: d => d.cpu_percent, render: d => (d.cpu_percent == null ? '–' : `${Math.round(d.cpu_percent)}%`) },
            { key: 'latency', label: 'Latency', num: true, nowrap: true, hidden: true, value: d => d.latency_ms, render: d => (d.latency_ms == null ? '–' : `${d.latency_ms.toFixed(1)} ms`) },
            { key: 'uptime', label: 'Uptime', num: true, nowrap: true, value: d => d.uptime_s, render: d => (d.status === 'up' && d.snmp_version !== 'none' ? duration(d.uptime_s) : '–') },
            { key: 'polled', label: 'Last poll', num: true, nowrap: true, value: d => d.last_polled_at, render: d => ago(d.last_polled_at) },
          ]} />
        </section>
      )}
    </>
  )
}
