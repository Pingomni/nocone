import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Card, Confirm, Status, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { deviceName, type Device } from '../lib/types'

interface Window {
  id: string
  name: string
  starts_at: string
  ends_at: string
  repeats: 'none' | 'daily' | 'weekly'
  device_id: string
  group_id: string
  target_name: string
  created_by: string
  status: 'scheduled' | 'active' | 'finished'
  next_start: string
  next_end: string
}

const REPEATS = { none: 'Once', daily: 'Every day', weekly: 'Every week' }
const STATUS_ORDER = { active: 0, scheduled: 1, finished: 2 }

function localInput(date: Date) {
  const shifted = new Date(date.getTime() - date.getTimezoneOffset() * 60_000)
  return shifted.toISOString().slice(0, 16)
}

function target(w: Window) {
  if (w.device_id) return w.target_name || 'A device'
  if (w.group_id) return `Group: ${w.target_name}`
  return 'All devices'
}

function statusOf(w: Window) {
  if (w.status === 'active') return <Status kind="warning">Under way</Status>
  if (w.status === 'scheduled') return <Status kind="off">Scheduled</Status>
  return <Status kind="good">Finished</Status>
}

export function Maintenance({ canWrite, isAdmin }: { canWrite: boolean; isAdmin: boolean }) {
  usePageTitle('Maintenance')
  const queryClient = useQueryClient()
  const windows = useQuery({ queryKey: ['maintenance-windows'], queryFn: () => api.get<Window[]>('/maintenance-windows'), refetchInterval: 30_000 })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices?limit=5000'), enabled: canWrite })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<{ id: string; name: string }[]>('/groups'), enabled: canWrite && isAdmin })
  const [name, setName] = useState('')
  const [choice, setChoice] = useState('all')
  const [starts, setStarts] = useState(() => localInput(new Date(Date.now() + 3_600_000)))
  const [ends, setEnds] = useState(() => localInput(new Date(Date.now() + 2 * 3_600_000)))
  const [repeats, setRepeats] = useState<Window['repeats']>('none')
  const [removing, setRemoving] = useState<Window | null>(null)
  const [error, setError] = useState('')
  const refresh = () => {
    queryClient.invalidateQueries({ queryKey: ['maintenance-windows'] })
    queryClient.invalidateQueries({ queryKey: ['devices'] })
  }
  const create = useMutation({
    mutationFn: () => {
      const [kind, id] = choice.split(':')
      return api.post('/maintenance-windows', {
        name,
        starts_at: new Date(starts).toISOString(),
        ends_at: new Date(ends).toISOString(),
        repeats,
        device_id: kind === 'device' ? id : '',
        group_id: kind === 'group' ? id : '',
      })
    },
    onSuccess: () => { setName(''); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({
    mutationFn: (w: Window) => api.delete(`/maintenance-windows/${w.id}`),
    onSuccess: () => { setRemoving(null); refresh() },
    onError: e => { setRemoving(null); setError(e.message) },
  })
  const list = [...(windows.data ?? [])].sort((a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || a.next_start.localeCompare(b.next_start))
  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    create.mutate()
  }
  return (
    <>
      <div className="head"><h1>Maintenance<span className="sub">Alerts and notifications are held for these devices while a window runs. Polling and graphs carry on.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {windows.isPending && <p role="status" className="loading">Loading…</p>}
          {windows.isError && <div className="notice" role="alert">{windows.error.message}</div>}
          {windows.data?.length === 0 && <p className="dim">Nothing planned.</p>}
          {list.length > 0 && (
            <div className="tbl">
              <table>
                <thead><tr><th>Window</th><th>Status</th><th>Covers</th><th>Starts</th><th>Ends</th><th>Repeats</th>{canWrite && <th />}</tr></thead>
                <tbody>
                  {list.map(w => (
                    <tr key={w.id}>
                      <td><strong>{w.name}</strong>{w.created_by && <span className="port-alias">By {w.created_by}</span>}</td>
                      <td>{statusOf(w)}</td>
                      <td>{target(w)}</td>
                      <td className="nw">{new Date(w.next_start).toLocaleString()}</td>
                      <td className="nw">{new Date(w.next_end).toLocaleString()}</td>
                      <td>{REPEATS[w.repeats]}</td>
                      {canWrite && <td className="table-actions"><button type="button" className="btn small" onClick={() => setRemoving(w)}>Remove</button></td>}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        {canWrite && (
          <Card className="s12" title="Plan a window">
            <form className="form maintenance-form" onSubmit={submit}>
              {error && <div className="flash" role="alert">{error}</div>}
              <div className="row even">
                <label className="field">Name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
                <label className="field">Covers
                  <select className="input" value={choice} onChange={e => setChoice(e.target.value)}>
                    <option value="all">All devices</option>
                    {!!groups.data?.length && <optgroup label="Groups">{groups.data.map(g => <option key={g.id} value={`group:${g.id}`}>{g.name}</option>)}</optgroup>}
                    {!!devices.data?.length && <optgroup label="Devices">{devices.data.map(d => <option key={d.id} value={`device:${d.id}`}>{deviceName(d)}</option>)}</optgroup>}
                  </select>
                </label>
              </div>
              <div className="row three">
                <label className="field">Starts<input className="input" type="datetime-local" required value={starts} onChange={e => setStarts(e.target.value)} /></label>
                <label className="field">Ends<input className="input" type="datetime-local" required value={ends} onChange={e => setEnds(e.target.value)} /></label>
                <label className="field">Repeats
                  <select className="input" value={repeats} onChange={e => setRepeats(e.target.value as Window['repeats'])}>
                    {Object.entries(REPEATS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
                  </select>
                </label>
              </div>
              <div className="form-actions"><button className="btn primary" disabled={create.isPending}>{create.isPending ? 'Saving…' : 'Plan window'}</button></div>
            </form>
          </Card>
        )}
      </div>
      <Confirm open={removing !== null} title={`Remove ${removing?.name}?`} body={removing?.status === 'active' ? 'It is under way, so its devices are released now and alerts start again.' : 'It will no longer run.'} confirm="Remove window" busy={remove.isPending} onConfirm={() => removing && remove.mutate(removing)} onCancel={() => setRemoving(null)} />
    </>
  )
}
