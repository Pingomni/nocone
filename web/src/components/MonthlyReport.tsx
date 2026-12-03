import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { Download, FileText } from 'lucide-react'
import { api } from '../lib/api'
import type { Device } from '../lib/types'
import { monthlyReportLink, reportMonths } from '../lib/monthly'

const CONTENTS = [
  ['Availability', 'Percentage for the month, a cell for each day, and every outage with when it began and how long it lasted.'],
  ['Response', 'Average, 95th percentile and highest response time, and packet loss.'],
  ['Load and health', 'Processor load, memory, storage, temperatures, fans, power and supplies: lowest, average and highest of the month.'],
  ['Ports and traffic', 'What the device carried each day, and for the busiest ports: volume, peaks, 95th percentile, errors and discards.'],
  ['What went wrong', 'Alerts and problems with when they started and ended, faults that stand now, and VPN tunnels that are down.'],
  ['What changed', 'Restarts, configuration changes, and hardware added or removed.'],
]

export function MonthlyReport({ canGroups }: { canGroups: boolean }) {
  const months = reportMonths()
  // The last month that ended is the one people usually want.
  const [month, setMonth] = useState(months[1].value)
  const [scope, setScope] = useState('')
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<{ id: string; name: string }[]>('/groups'), enabled: canGroups })
  const sorted = [...(devices.data ?? [])].sort((a, b) => (a.display_name || a.sys_name || a.host).localeCompare(b.display_name || b.sys_name || b.host))
  return (
    <div className="monthly-report">
      <div className="row" style={{ alignItems: 'flex-end' }}>
        <label className="field">Month
          <select className="input" value={month} onChange={e => setMonth(e.target.value)}>{months.map(m => <option key={m.value} value={m.value}>{m.label}</option>)}</select>
        </label>
        <label className="field">Devices
          <select className="input" value={scope} onChange={e => setScope(e.target.value)}>
            <option value="">All devices, a page each</option>
            {!!groups.data?.length && <optgroup label="A group">{groups.data.map(g => <option key={g.id} value={`group:${g.id}`}>{g.name}</option>)}</optgroup>}
            <optgroup label="One device">{sorted.map(d => <option key={d.id} value={`device:${d.id}`}>{d.display_name || d.sys_name || d.host}</option>)}</optgroup>
          </select>
        </label>
        <div className="form-actions">
          <a className="btn primary" href={monthlyReportLink(month, scope)} target="_blank" rel="noreferrer"><FileText size={15} aria-hidden="true" /> Open report</a>
          <a className="btn" href={monthlyReportLink(month, scope, true)}><Download size={15} aria-hidden="true" /> Download</a>
        </div>
      </div>
      <p className="dim" style={{ marginTop: 10 }}>The report opens in a new tab as one document. To keep it as a PDF, print it from there and choose "Save as PDF"; each device starts on a new page.</p>
      <div className="tbl" style={{ marginTop: 14 }}><table>
        <thead><tr><th>For each device</th><th>What the report shows</th></tr></thead>
        <tbody>{CONTENTS.map(([name, text]) => <tr key={name}><td className="nw">{name}</td><td>{text}</td></tr>)}</tbody>
      </table></div>
    </div>
  )
}
