import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { RuleEditor } from '../components/RuleEditor'
import { Card, Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { count } from '../lib/format'
import { NEW_RULE, rulesReady } from '../lib/rules'
import { deviceName, type Device, type DeviceField, type GroupRule } from '../lib/types'
import { describeRules } from './Groups'

interface SetupRule {
  id: string
  label: string
  rules: GroupRule[]
  match_any: boolean
  poll_interval_s: number | null
  parent_id: string | null
  parent_name: string
  notes: string | null
  maintenance_hours: number | null
  applied: number
}

function sets(r: SetupRule): string {
  const out: string[] = []
  if (r.poll_interval_s != null) out.push(`poll every ${r.poll_interval_s} s`)
  if (r.parent_id) out.push(`upstream ${r.parent_name || 'device'}`)
  if (r.notes) out.push('notes')
  if (r.maintenance_hours != null) out.push(`${r.maintenance_hours} h maintenance`)
  return out.join(', ')
}

export function SetupRules() {
  usePageTitle('Setup rules')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['setup-rules'], queryFn: () => api.get<SetupRule[]>('/setup-rules') })
  const fieldList = useQuery({ queryKey: ['device-fields'], queryFn: () => api.get<DeviceField[]>('/device-fields') })
  const fieldNames = Object.fromEntries((fieldList.data ?? []).map(f => [f.id, f.name]))
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [label, setLabel] = useState('')
  const [rules, setRules] = useState<GroupRule[]>([{ ...NEW_RULE, field: 'host', op: 'in_subnet' }])
  const [matchAny, setMatchAny] = useState(false)
  const [poll, setPoll] = useState('')
  const [parent, setParent] = useState('')
  const [notes, setNotes] = useState('')
  const [maintenance, setMaintenance] = useState('')
  const [existing, setExisting] = useState(false)
  const [notice, setNotice] = useState('')
  const [deleting, setDeleting] = useState<SetupRule | null>(null)

  const [matches, setMatches] = useState<string[] | null>(null)
  const key = JSON.stringify([rules, matchAny])
  const ready = rulesReady(rules)
  useEffect(() => {
    if (!ready) return
    let live = true
    const timer = setTimeout(() => {
      api.post<{ devices: string[] }>('/setup-rules/preview', { rules, match_any: matchAny })
        .then(r => { if (live) setMatches(r.devices) })
        .catch(() => { if (live) setMatches(null) })
    }, 350)
    return () => { live = false; clearTimeout(timer) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, ready])

  const nothing = !poll && !parent && !notes.trim() && !maintenance
  const add = useMutation({
    mutationFn: () => api.post<{ id: string; applied: number }>('/setup-rules', {
      label, rules, match_any: matchAny, existing,
      poll_interval_s: poll ? Number(poll) : null,
      parent_id: parent || null,
      notes: notes.trim() ? notes : null,
      maintenance_hours: maintenance ? Number(maintenance) : null,
    }),
    onSuccess: res => {
      setNotice(`Rule saved. New devices that match are set up after their first poll.${existing ? ` ${count(res.applied)} existing ${res.applied === 1 ? 'device was' : 'devices were'} set up now.` : ''}`)
      setLabel(''); setPoll(''); setParent(''); setNotes(''); setMaintenance(''); setExisting(false)
      queryClient.invalidateQueries({ queryKey: ['setup-rules'] })
    },
    onError: () => setNotice(''),
  })
  const remove = useMutation({
    mutationFn: (r: SetupRule) => api.delete(`/setup-rules/${r.id}`),
    onSuccess: () => { setDeleting(null); queryClient.invalidateQueries({ queryKey: ['setup-rules'] }) },
    onError: () => setDeleting(null),
  })
  function submit(event: FormEvent) {
    event.preventDefault()
    setNotice('')
    add.mutate()
  }

  return (
    <>
      <div className="head"><h1>Setup rules<span className="sub">Finish setting up each new device after its first poll, whether discovery or a person added it. To put devices in a group by the same conditions, use <Link to="/settings/groups">device groups</Link>; for their ports, <Link to="/settings/port-rules">port rules</Link>.</span></h1></div>
      <Card title="New rule">
        <form className="form" onSubmit={submit}>
          {add.isError && <div className="flash" role="alert">{add.error.message}</div>}
          {notice && <div className="discover-saved" role="status">{notice}</div>}
          <label className="field">Name<input className="input" required maxLength={80} value={label} onChange={e => setLabel(e.target.value)} placeholder="Branch offices" /></label>
          <div className="group-rules">
            <RuleEditor rules={rules} matchAny={matchAny} onRules={setRules} onMatchAny={setMatchAny} />
            {ready && matches && (
              <p className="rule-preview" role="status">{matches.length === 0 ? 'No device matches now. The rule waits for new ones.' : `${count(matches.length)} ${matches.length === 1 ? 'device matches' : 'devices match'} now, such as ${matches.slice(0, 6).join(', ')}.`}</p>
            )}
          </div>
          <fieldset className="setup-sets">
            <legend>What it sets <span className="hint">Leave empty what it shouldn't change.</span></legend>
            <div className="row even">
              <label className="field">Poll every (s)<input className="input" type="number" min={5} max={3600} value={poll} onChange={e => setPoll(e.target.value)} placeholder="Unchanged" /></label>
              <label className="field">Upstream device <span className="hint">If it fails, these devices' alerts are held back.</span><select className="input" value={parent} onChange={e => setParent(e.target.value)}>
                <option value="">Unchanged</option>
                {devices.data?.map(d => <option key={d.id} value={d.id}>{deviceName(d)}</option>)}
              </select></label>
            </div>
            <div className="row even">
              <label className="field">Add to notes<textarea className="input" rows={2} maxLength={2000} value={notes} onChange={e => setNotes(e.target.value)} placeholder="Unchanged" /></label>
              <label className="field">Maintenance after adding (hours) <span className="hint">No alerts while the new device is being set up.</span><input className="input" type="number" min={1} max={720} value={maintenance} onChange={e => setMaintenance(e.target.value)} placeholder="None" /></label>
            </div>
          </fieldset>
          <label className="check"><input type="checkbox" checked={existing} onChange={e => setExisting(e.target.checked)} /> Also apply it to the devices that match now</label>
          <div className="form-actions"><button className="btn primary" disabled={!ready || nothing || !label.trim() || add.isPending}>Save rule</button></div>
        </form>
      </Card>
      <Card title="Rules">
        {list.isError && <p role="alert">Couldn't load the rules.</p>}
        {list.data?.length === 0 && <p className="dim">No rules yet. New devices keep the settings they were added with.</p>}
        {!!list.data?.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Rule</th><th>For devices where</th><th>Sets</th><th className="num">Set up</th><th /></tr></thead>
              <tbody>
                {list.data.map(r => (
                  <tr key={r.id}>
                    <td>{r.label}</td>
                    <td>{describeRules(r.rules, r.match_any, fieldNames)}</td>
                    <td>{sets(r)}</td>
                    <td className="num">{count(r.applied)}</td>
                    <td><button className="btn" onClick={() => setDeleting(r)}>Delete</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      </Card>
      <Confirm open={!!deleting} title={`Delete rule "${deleting?.label}"?`} body="New devices stop being set up by it. Devices it already set up keep their settings." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
