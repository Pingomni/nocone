import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Confirm, usePageTitle } from '../components/ui'
import { Drawer } from '../components/Drawer'
import { Plus } from 'lucide-react'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import { deviceName, type Device } from '../lib/types'

const LEVELS = ['Emergency', 'Alert', 'Critical', 'Error', 'Warning', 'Notice', 'Info', 'Debug']

interface SyslogFilter {
  id: string
  label: string
  text_pattern: string
  app_pattern: string
  device_id: string
  device_name: string
  action: 'drop' | 'severity'
  severity: number | null
  hits: number
  last_hit_at: string | null
  created_by: string
  created_at: string
}
interface Preview { checked: number; matched: number; examples: string[] }

export function SyslogFilters() {
  usePageTitle('Syslog filters')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['syslog-filters'], queryFn: () => api.get<SyslogFilter[]>('/syslog/filters'), refetchInterval: 30_000 })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [text, setText] = useState('')
  const [app, setApp] = useState('')
  const [device, setDevice] = useState('')
  const [action, setAction] = useState<'drop' | 'severity'>('drop')
  const [severity, setSeverity] = useState(6)
  const [label, setLabel] = useState('')
  const [notice, setNotice] = useState('')
  const [adding, setAdding] = useState(false)
  const [deleting, setDeleting] = useState<SyslogFilter | null>(null)
  const empty = !text.trim() && !app.trim()

  const [preview, setPreview] = useState<Preview | null>(null)
  useEffect(() => {
    if (empty) return
    let live = true
    const timer = setTimeout(() => {
      api.post<Preview>('/syslog/filters/preview', { text_pattern: text, app_pattern: app, device_id: device, action: 'drop' })
        .then(p => { if (live) setPreview(p) })
        .catch(() => { if (live) setPreview(null) })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
  }, [text, app, device, empty])

  const add = useMutation({
    mutationFn: () => api.post('/syslog/filters', { label, text_pattern: text, app_pattern: app, device_id: device, action, severity: action === 'severity' ? severity : null }),
    onSuccess: () => {
      setAdding(false)
      setNotice(action === 'drop' ? 'Filter saved. Matching messages are dropped from within half a minute.' : `Filter saved. Matching messages are stored as ${LEVELS[severity]} from within half a minute.`)
      setText(''); setApp(''); setDevice(''); setLabel(''); setPreview(null)
      queryClient.invalidateQueries({ queryKey: ['syslog-filters'] })
    },
    onError: () => setNotice(''),
  })
  const remove = useMutation({
    mutationFn: (f: SyslogFilter) => api.delete(`/syslog/filters/${f.id}`),
    onSuccess: () => { setDeleting(null); queryClient.invalidateQueries({ queryKey: ['syslog-filters'] }) },
    onError: () => setDeleting(null),
  })


  return (
    <>
      <div className="page-head">
        <div>
          <h1>Syslog filters</h1>
          <p>Drop noisy messages before they're stored, or store them with another severity. The first filter that matches decides. To keep only some severities, see <Link to="/settings/data">Data and history</Link>.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => { setNotice(''); add.reset(); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Add filter</button>
      </div>
      {notice && <div className="discover-saved" role="status" style={{ marginBottom: 12 }}>{notice}</div>}
      <Drawer wide open={adding} onClose={() => setAdding(false)} title="Add syslog filter" onSubmit={() => { setNotice(''); add.mutate() }}
        footer={<><button className="btn primary" disabled={empty || add.isPending}>Save filter</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
          {add.isError && <div className="flash" role="alert">{add.error.message}</div>}
          <fieldset className="rule-action">
            <legend>What the filter does</legend>
            <label className={action === 'drop' ? 'rule-choice on' : 'rule-choice'}>
              <input type="radio" name="action" checked={action === 'drop'} onChange={() => setAction('drop')} />
              <span className="rule-choice-title">Drop the message</span>
              <span className="rule-choice-text">It isn't stored, searched or used by any check.</span>
            </label>
            <label className={action === 'severity' ? 'rule-choice on' : 'rule-choice'}>
              <input type="radio" name="action" checked={action === 'severity'} onChange={() => setAction('severity')} />
              <span className="rule-choice-title">Change its severity</span>
              <span className="rule-choice-text">Store it as another level, to calm a noisy error or raise one that matters.</span>
            </label>
          </fieldset>
          <div className="row even">
            <label className="field">Message text <span className="hint">Plain text is found anywhere. With * or ? the whole message must match, such as %LINK-3-*.</span><input className="input mono" spellCheck={false} value={text} onChange={e => setText(e.target.value)} placeholder="dhcp lease" /></label>
            <label className="field">Program <span className="hint">The program that sent it, such as sshd or dhcp. Optional.</span><input className="input mono" spellCheck={false} value={app} onChange={e => setApp(e.target.value)} placeholder="Any program" /></label>
          </div>
          <div className="row even">
            <label className="field">From<select className="input" value={device} onChange={e => setDevice(e.target.value)}>
              <option value="">Every device</option>
              {devices.data?.map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
            </select></label>
            {action === 'severity' ? (
              <label className="field">Store as<select className="input" value={severity} onChange={e => setSeverity(Number(e.target.value))}>
                {LEVELS.map((l, i) => <option key={l} value={i}>{l}</option>)}
              </select></label>
            ) : (
              <label className="field">Name of the filter <span className="hint">Optional.</span><input className="input" maxLength={80} value={label} onChange={e => setLabel(e.target.value)} /></label>
            )}
          </div>
          {!empty && preview && (
            <div className="rule-preview" role="status">
              {preview.checked === 0 ? 'No messages stored yet to try it on.'
                : preview.matched === 0 ? `Matches none of the last ${count(preview.checked)} messages.`
                : <>Matches <b>{count(preview.matched)}</b> of the last {count(preview.checked)} messages, such as:
                  <ul className="filter-examples">{preview.examples.map((e, i) => <li key={i} className="mono">{e}</li>)}</ul></>}
            </div>
          )}
      </Drawer>
      {list.data && (
        <ul className="slist static" aria-label="Filters">
          {list.data.length === 0 && <li className="slist-empty">No filters. Every message from a known device is stored as it arrives.</li>}
          {list.data.map(f => (
            <li key={f.id} className="slist-row">
              <div><span className="slist-name">{f.label}</span><span className="slist-sub">{[f.text_pattern && `Text ${f.text_pattern}`, f.app_pattern && `Program ${f.app_pattern}`, f.device_name ? `From ${f.device_name}` : 'From every device'].filter(Boolean).join(', ')}</span></div>
              <div className="slist-facts">{f.hits === 0 ? 'Caught nothing yet' : `Caught ${count(f.hits)}, last ${f.last_hit_at ? ago(f.last_hit_at) : ''}`}</div>
              <div className="slist-flags"><span className={f.action === 'drop' ? 'flag warn' : 'flag off'}>{f.action === 'drop' ? 'Drops' : `Stores as ${LEVELS[f.severity ?? 6]}`}</span></div>
              <div className="slist-side"><button type="button" className="btn small" onClick={() => setDeleting(f)}>Delete</button></div>
            </li>
          ))}
        </ul>
      )}
      {list.isError && <div className="notice" role="alert">Couldn't load them.</div>}
      {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      <Confirm open={!!deleting} title={`Delete filter "${deleting?.label}"?`} body="Matching messages are stored as they arrive again, from within half a minute." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
