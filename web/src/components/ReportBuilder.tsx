import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { ArrowDown, ArrowUp, Plus, X } from 'lucide-react'
import { useState } from 'react'
import { Confirm } from './ui'
import { Drawer, DrawerDanger } from './Drawer'
import { api } from '../lib/api'
import { deviceName, type Device } from '../lib/types'

export interface ReportColumn { id: string; level: 'device' | 'port'; label: string; help: string }
export interface CustomReport {
  id: string
  name: string
  level: 'device' | 'port'
  columns: string[]
  group_id: string
  device_ids: string[]
  port_match: string
  sort_by: string
  sort_desc: boolean
  limit: number
  days: number
  created_by: string
}
export interface CustomReportList { reports: CustomReport[]; columns: ReportColumn[] }

export function useCustomReports() {
  return useQuery({ queryKey: ['custom-reports'], queryFn: () => api.get<CustomReportList>('/reports/custom') })
}

const EMPTY: Omit<CustomReport, 'id' | 'created_by'> = { name: '', level: 'device', columns: ['availability', 'latency_avg'], group_id: '', device_ids: [], port_match: '', sort_by: 'availability', sort_desc: false, limit: 500, days: 30 }

/** Puts a report together: rows, columns in order, which devices, sorting, period. */
export function ReportBuilder({ report, columns, canGroups, onClose, onSaved }: { report: CustomReport | null; columns: ReportColumn[]; canGroups: boolean; onClose: () => void; onSaved: (id: string) => void }) {
  const queryClient = useQueryClient()
  const [form, setForm] = useState(report ?? { ...EMPTY, id: '', created_by: '' })
  const [deleting, setDeleting] = useState(false)
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<{ id: string; name: string }[]>('/groups'), enabled: canGroups })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const scope = form.device_ids.length > 0 ? 'devices' : form.group_id ? 'group' : 'all'
  const available = columns.filter(c => c.level === form.level && !form.columns.includes(c.id))
  const label = (id: string) => columns.find(c => c.id === id)?.label ?? id
  const set = (change: Partial<CustomReport>) => setForm({ ...form, ...change })
  const setLevel = (level: CustomReport['level']) => {
    const first = level === 'device' ? ['availability', 'latency_avg'] : ['in_p95', 'out_p95', 'peak_use']
    set({ level, columns: first, sort_by: first[0], sort_desc: level === 'port' })
  }
  const move = (i: number, by: number) => {
    const next = [...form.columns]
    ;[next[i], next[i + by]] = [next[i + by], next[i]]
    set({ columns: next })
  }
  const save = useMutation({
    mutationFn: () => {
      const body = { ...form, device_ids: scope === 'devices' ? form.device_ids : [], group_id: scope === 'group' ? form.group_id : '' }
      return report ? api.put<{ id: string }>(`/reports/custom/${report.id}`, body) : api.post<{ id: string }>('/reports/custom', body)
    },
    onSuccess: result => { queryClient.invalidateQueries({ queryKey: ['custom-reports'] }); queryClient.invalidateQueries({ queryKey: ['custom-report'] }); onSaved(result.id) },
  })
  const remove = useMutation({
    mutationFn: () => api.delete(`/reports/custom/${report?.id}`),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['custom-reports'] }); queryClient.invalidateQueries({ queryKey: ['report-schedules'] }); onClose() },
  })
  return (
    <Drawer wide open onClose={onClose} onSubmit={() => save.mutate()} title={report ? report.name : 'New report'}
      sub="Choose what each row is, the columns to show, and which devices. Everyone in your organization can run it, and see only the devices they may see."
      footer={<><button className="btn primary" disabled={save.isPending || form.columns.length === 0}>{report ? 'Save changes' : 'Save report'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <label className="field">Name<input className="input" required autoFocus maxLength={128} value={form.name} onChange={e => set({ name: e.target.value })} placeholder="Monthly customer traffic" /></label>
      <fieldset className="rule-action">
        <legend>One row for each</legend>
        <label className={form.level === 'device' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="report-level" checked={form.level === 'device'} onChange={() => setLevel('device')} />
          <span className="rule-choice-title">Device</span>
          <span className="rule-choice-text">Availability, latency, loss, CPU, and traffic added up over its ports.</span>
        </label>
        <label className={form.level === 'port' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="report-level" checked={form.level === 'port'} onChange={() => setLevel('port')} />
          <span className="rule-choice-title">Port</span>
          <span className="rule-choice-text">Traffic average, peak and 95th percentile, use, volume, errors and discards.</span>
        </label>
      </fieldset>
      <div className="field">
        <span>Columns, in order</span>
        <ol className="builder-columns">
          {form.columns.map((id, i) => (
            <li key={id}>
              <span>{label(id)}</span>
              <button type="button" className="icon-btn" aria-label={`Move ${label(id)} up`} disabled={i === 0} onClick={() => move(i, -1)}><ArrowUp size={14} aria-hidden="true" /></button>
              <button type="button" className="icon-btn" aria-label={`Move ${label(id)} down`} disabled={i === form.columns.length - 1} onClick={() => move(i, 1)}><ArrowDown size={14} aria-hidden="true" /></button>
              <button type="button" className="icon-btn" aria-label={`Remove ${label(id)}`} onClick={() => set({ columns: form.columns.filter(c => c !== id), sort_by: form.sort_by === id ? '' : form.sort_by })}><X size={14} aria-hidden="true" /></button>
            </li>
          ))}
        </ol>
        {available.length > 0 && form.columns.length < 20 && (
          <div className="builder-add">
            {available.map(c => <button key={c.id} type="button" className="btn small" title={c.help || undefined} onClick={() => set({ columns: [...form.columns, c.id] })}><Plus size={12} aria-hidden="true" /> {c.label}</button>)}
          </div>
        )}
      </div>
      <label className="field">Devices<select className="input" value={scope} onChange={e => {
        const v = e.target.value
        if (v === 'all') set({ group_id: '', device_ids: [] })
        if (v === 'group') set({ device_ids: [], group_id: groups.data?.[0]?.id ?? '' })
        if (v === 'devices') set({ group_id: '', device_ids: devices.data?.slice(0, 1).map(d => d.id) ?? [] })
      }}>
        <option value="all">Every device</option>
        {canGroups && (groups.data?.length ?? 0) > 0 && <option value="group">A device group</option>}
        <option value="devices">Chosen devices</option>
      </select></label>
      {scope === 'group' && (
        <label className="field">Group<select className="input" value={form.group_id} onChange={e => set({ group_id: e.target.value })}>
          {groups.data?.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}
        </select></label>
      )}
      {scope === 'devices' && (
        <div className="field">
          <span>Chosen devices</span>
          <div className="builder-devices">
            {devices.data?.map(d => (
              <label className="check" key={d.id}><input type="checkbox" checked={form.device_ids.includes(d.id)} onChange={e => set({ device_ids: e.target.checked ? [...form.device_ids, d.id] : form.device_ids.filter(x => x !== d.id) })} /> {deviceName(d)}</label>
            ))}
          </div>
        </div>
      )}
      {form.level === 'port' && (
        <label className="field">Only ports whose name or description contains <span className="hint">Optional, such as Cust: or Transit.</span>
          <input className="input" maxLength={100} value={form.port_match} onChange={e => set({ port_match: e.target.value })} placeholder="Every port" /></label>
      )}
      <div className="row even">
        <label className="field">Sort by<select className="input" value={form.sort_by} onChange={e => set({ sort_by: e.target.value })}>
          <option value="name">Name</option>
          {form.columns.map(id => <option key={id} value={id}>{label(id)}</option>)}
        </select></label>
        <label className="field">Order<select className="input" value={form.sort_desc ? 'desc' : 'asc'} onChange={e => set({ sort_desc: e.target.value === 'desc' })}>
          <option value="desc">Highest first</option>
          <option value="asc">Lowest first</option>
        </select></label>
      </div>
      <div className="row even">
        <label className="field">Usual period<select className="input" value={form.days} onChange={e => set({ days: Number(e.target.value) })}>
          {[1, 7, 30, 90, 365].map(d => <option key={d} value={d}>Last {d === 1 ? 'day' : `${d} days`}</option>)}
        </select></label>
        <label className="field">At most this many rows<input className="input" type="number" min={1} max={5000} value={form.limit} onChange={e => set({ limit: Number(e.target.value) })} /></label>
      </div>
      {report && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete report</button></DrawerDanger>}
      <Confirm open={deleting} title={`Delete ${report?.name}?`} body="Its schedules stop too." confirm="Delete report" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

/** A saved report's table, run for a period. */
export function CustomReportView({ report, days }: { report: CustomReport; days: string }) {
  const result = useQuery({ queryKey: ['custom-report', report.id, days], queryFn: () => api.get<{ columns: string[]; rows: string[][] }>(`/reports/custom/${report.id}?days=${days}`) })
  if (result.isPending) return <p role="status">Building the report…</p>
  if (result.isError) return <div className="notice" role="alert">{result.error.message}</div>
  if (result.data.rows.length === 0) return <p className="dim">Nothing to show: no devices or ports match, or there is no history yet for this period.</p>
  return (
    <div className="tbl"><table>
      <thead><tr>{result.data.columns.map(c => <th key={c}>{c}</th>)}</tr></thead>
      <tbody>{result.data.rows.map((row, i) => <tr key={i}>{row.map((cell, j) => <td key={j} className={/^-?[0-9.]+$/.test(cell) ? 'num' : ''}>{cell === '' && j > 1 ? <span className="dim">No data</span> : cell}</td>)}</tr>)}</tbody>
    </table></div>
  )
}


