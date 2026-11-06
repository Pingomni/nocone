import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Drawer } from '../components/Drawer'
import { Confirm, usePageTitle } from '../components/ui'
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

// when says when a window runs, in words: "Now until 18:00", "Tomorrow 02:00 to 04:00".
function when(w: Window) {
  const start = new Date(w.next_start)
  const end = new Date(w.next_end)
  const day = (d: Date) => d.toLocaleDateString(undefined, { weekday: 'short', month: 'short', day: 'numeric' })
  const time = (d: Date) => d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
  if (w.status === 'active') return `Now until ${day(end) === day(new Date()) ? time(end) : `${day(end)} ${time(end)}`}`
  if (w.status === 'finished') return `Ended ${day(end)} ${time(end)}`
  return day(start) === day(end) ? `${day(start)}, ${time(start)} to ${time(end)}` : `${day(start)} ${time(start)} to ${day(end)} ${time(end)}`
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
  const [planning, setPlanning] = useState(false)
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
    onSuccess: () => { setName(''); setError(''); setPlanning(false); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({
    mutationFn: (w: Window) => api.delete(`/maintenance-windows/${w.id}`),
    onSuccess: () => { setRemoving(null); refresh() },
    onError: e => { setRemoving(null); setError(e.message) },
  })
  const list = [...(windows.data ?? [])].sort((a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status] || a.next_start.localeCompare(b.next_start))
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Maintenance</h1>
          <p>While a window runs, alerts and notifications are held for its devices. Polling and graphs carry on.</p>
        </div>
        {canWrite && <button type="button" className="btn primary" onClick={() => { setError(''); setPlanning(true) }}><Plus size={15} aria-hidden="true" /> Plan a window</button>}
      </div>
      {error && !planning && <div className="flash" role="alert">{error}</div>}
      {windows.isError && <div className="notice" role="alert">{windows.error.message}</div>}
      {windows.data && (
        <ul className="slist static" aria-label="Maintenance windows">
          {list.length === 0 && <li className="slist-empty">Nothing planned. Plan a window before work on the network, so it doesn't page anyone.</li>}
          {list.map(w => (
            <li key={w.id} className={w.status === 'finished' ? 'slist-row off' : 'slist-row'}>
              <div><span className="slist-name">{w.name}</span><span className="slist-sub">{target(w)}{w.created_by && `, planned by ${w.created_by}`}</span></div>
              <div className="slist-facts">{when(w)}</div>
              <div className="slist-flags">
                {w.status === 'active' && <span className="flag warn">Under way</span>}
                {w.repeats !== 'none' && <span className="flag off">{REPEATS[w.repeats]}</span>}
              </div>
              <div className="slist-side">{canWrite && <button type="button" className="btn small" onClick={() => setRemoving(w)}>Remove</button>}</div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={planning} onClose={() => setPlanning(false)} onSubmit={() => { setError(''); create.mutate() }} title="Plan a window"
        sub="Alerts for these devices are held from start to end."
        footer={<><button className="btn primary" disabled={create.isPending}>{create.isPending ? 'Saving…' : 'Plan window'}</button><button type="button" className="btn" onClick={() => setPlanning(false)}>Cancel</button></>}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Core switch upgrade" /></label>
        <label className="field">Covers
          <select className="input" value={choice} onChange={e => setChoice(e.target.value)}>
            <option value="all">All devices</option>
            {!!groups.data?.length && <optgroup label="Groups">{groups.data.map(g => <option key={g.id} value={`group:${g.id}`}>{g.name}</option>)}</optgroup>}
            {!!devices.data?.length && <optgroup label="Devices">{devices.data.map(d => <option key={d.id} value={`device:${d.id}`}>{deviceName(d)}</option>)}</optgroup>}
          </select>
        </label>
        <div className="drawer-pair">
          <label className="field">Starts<input className="input" type="datetime-local" required value={starts} onChange={e => setStarts(e.target.value)} /></label>
          <label className="field">Ends<input className="input" type="datetime-local" required value={ends} onChange={e => setEnds(e.target.value)} /></label>
        </div>
        <label className="field">Repeats
          <select className="input" value={repeats} onChange={e => setRepeats(e.target.value as Window['repeats'])}>
            {Object.entries(REPEATS).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select>
        </label>
      </Drawer>
      <Confirm open={removing !== null} title={`Remove ${removing?.name}?`} body={removing?.status === 'active' ? 'It is under way, so its devices are released now and alerts start again.' : 'It will no longer run.'} confirm="Remove window" busy={remove.isPending} onConfirm={() => removing && remove.mutate(removing)} onCancel={() => setRemoving(null)} />
    </>
  )
}
