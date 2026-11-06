import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useState, type FormEvent } from 'react'
import { Card, Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'

interface TypeChoice { name: string; types: number[] }
interface PortRule {
  id: string
  label: string
  name_pattern: string
  descr_pattern: string
  types: number[]
  group_id: string
  group_name: string
  action: 'skip' | 'mute'
  created_by: string
  created_at: string
  ports: number
}
interface Preview { ports: number; devices: number; examples: string[] }

const ACTIONS = {
  mute: { title: 'Turn alerts off', text: 'Keep graphing these ports, but raise no alerts or problems about them.' },
  skip: { title: "Don't monitor", text: "Leave these ports out: they aren't stored, graphed or alerted on." },
}

export function PortRules() {
  usePageTitle('Port rules')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['port-rules'], queryFn: () => api.get<{ rules: PortRule[]; types: TypeChoice[] }>('/port-rules') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<{ id: string; name: string }[]>('/groups') })
  const [label, setLabel] = useState('')
  const [name, setName] = useState('')
  const [descr, setDescr] = useState('')
  const [typeNames, setTypeNames] = useState<string[]>([])
  const [group, setGroup] = useState('')
  const [action, setAction] = useState<'mute' | 'skip'>('mute')
  const [notice, setNotice] = useState('')
  const [deleting, setDeleting] = useState<PortRule | null>(null)
  const types = (list.data?.types ?? []).filter(t => typeNames.includes(t.name)).flatMap(t => t.types)
  const body = { label, name_pattern: name, descr_pattern: descr, types, group_id: group, action }
  const empty = !name.trim() && !descr.trim() && types.length === 0

  // What the rule would match, shown as it's written.
  const [preview, setPreview] = useState<Preview | null>(null)
  const key = JSON.stringify([name, descr, types, group])
  useEffect(() => {
    if (empty) return
    let live = true
    const timer = setTimeout(() => {
      api.post<Preview>('/port-rules/preview', { name_pattern: name, descr_pattern: descr, types, group_id: group, action: 'mute' })
        .then(p => { if (live) setPreview(p) })
        .catch(() => { if (live) setPreview(null) })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, empty])

  const add = useMutation({
    mutationFn: () => api.post<{ id: string; changed: number }>('/port-rules', body),
    onSuccess: res => {
      setNotice(`Rule saved. ${action === 'skip' ? `${count(res.changed)} ${res.changed === 1 ? 'port is' : 'ports are'} no longer monitored.` : `Alerts are off for ${count(res.changed)} ${res.changed === 1 ? 'port' : 'ports'}.`} New ports that match are handled the same way.`)
      setLabel(''); setName(''); setDescr(''); setTypeNames([]); setGroup(''); setPreview(null)
      queryClient.invalidateQueries({ queryKey: ['port-rules'] })
    },
    onError: () => setNotice(''),
  })
  const remove = useMutation({
    mutationFn: (r: PortRule) => api.delete(`/port-rules/${r.id}`),
    onSuccess: () => { setDeleting(null); queryClient.invalidateQueries({ queryKey: ['port-rules'] }) },
    onError: () => setDeleting(null),
  })
  function submit(event: FormEvent) {
    event.preventDefault()
    setNotice('')
    add.mutate()
  }
  const typeLabel = (r: PortRule) => (list.data?.types ?? []).filter(t => t.types.some(n => r.types.includes(n))).map(t => t.name).join(', ')

  return (
    <>
      <div className="head"><h1>Port rules<span className="sub">Decide for every device at once which ports NOCOne leaves out or keeps quiet, such as VLANs, tunnels or customer ports.</span></h1></div>
      <Card title="New rule">
        <form className="form" onSubmit={submit}>
          {add.isError && <div className="flash" role="alert">{add.error.message}</div>}
          {notice && <div className="discover-saved" role="status">{notice}</div>}
          <fieldset className="rule-action">
            <legend>What the rule does</legend>
            {(['mute', 'skip'] as const).map(a => (
              <label key={a} className={action === a ? 'rule-choice on' : 'rule-choice'}>
                <input type="radio" name="action" checked={action === a} onChange={() => setAction(a)} />
                <span className="rule-choice-title">{ACTIONS[a].title}</span>
                <span className="rule-choice-text">{ACTIONS[a].text}</span>
              </label>
            ))}
          </fieldset>
          <div className="row even">
            <label className="field">Port name <span className="hint">Such as vlan* or &lt;l2tp-*&gt;. * is any text, ? one character. Separate several with spaces.</span><input className="input mono" spellCheck={false} value={name} onChange={e => setName(e.target.value)} placeholder="vlan*" /></label>
            <label className="field">Description <span className="hint">Matches the port's description, the same way.</span><input className="input" spellCheck={false} value={descr} onChange={e => setDescr(e.target.value)} placeholder="*customer*" /></label>
          </div>
          <fieldset className="rule-types">
            <legend>Type <span className="hint">Any type if none is ticked.</span></legend>
            {(list.data?.types ?? []).map(t => (
              <label key={t.name} className="check"><input type="checkbox" checked={typeNames.includes(t.name)} onChange={e => setTypeNames(e.target.checked ? [...typeNames, t.name] : typeNames.filter(n => n !== t.name))} /> {t.name}</label>
            ))}
          </fieldset>
          <div className="row even">
            <label className="field">Devices<select className="input" value={group} onChange={e => setGroup(e.target.value)}>
              <option value="">Every device</option>
              {groups.data?.map(g => <option key={g.id} value={g.id}>Only group {g.name}</option>)}
            </select></label>
            <label className="field">Name of the rule <span className="hint">Optional. Named after what it matches otherwise.</span><input className="input" maxLength={80} value={label} onChange={e => setLabel(e.target.value)} /></label>
          </div>
          {!empty && preview && (
            <p className="rule-preview" role="status">
              {preview.ports === 0 ? 'Matches no ports yet. It will apply to matching ports when they appear.'
                : <>Matches <b>{count(preview.ports)}</b> {preview.ports === 1 ? 'port' : 'ports'} on {count(preview.devices)} {preview.devices === 1 ? 'device' : 'devices'}, such as <span className="mono">{preview.examples.join(', ')}</span>.</>}
            </p>
          )}
          <div className="form-actions"><button className="btn primary" disabled={empty || add.isPending}>{action === 'skip' ? 'Save and stop monitoring' : 'Save and turn alerts off'}</button></div>
        </form>
      </Card>
      <Card title="Rules">
        {list.isError && <p role="alert">Couldn't load the rules.</p>}
        {list.data?.rules.length === 0 && <p className="dim">No rules yet. Every port is monitored, unless its alerts were turned off on its own page.</p>}
        {!!list.data?.rules.length && (
          <div className="tbl">
            <table>
              <thead><tr><th>Rule</th><th>Matches</th><th>Does</th><th>Devices</th><th>Added</th><th /></tr></thead>
              <tbody>
                {list.data.rules.map(r => (
                  <tr key={r.id}>
                    <td>{r.label}</td>
                    <td className="rule-match">
                      {r.name_pattern && <span>Name <code>{r.name_pattern}</code></span>}
                      {r.descr_pattern && <span>Description <code>{r.descr_pattern}</code></span>}
                      {r.types.length > 0 && <span>Type {typeLabel(r)}</span>}
                    </td>
                    <td className="nw">{r.action === 'skip' ? "Doesn't monitor" : `Alerts off (${count(r.ports)})`}</td>
                    <td className="nw">{r.group_name ? `Group ${r.group_name}` : 'Every device'}</td>
                    <td className="nw" title={r.created_by ? `By ${r.created_by}` : undefined}>{ago(r.created_at)}</td>
                    <td><button className="btn" onClick={() => setDeleting(r)}>Delete</button></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      </Card>
      <Confirm open={!!deleting} title={`Delete rule "${deleting?.label}"?`}
        body={deleting?.action === 'skip' ? 'Ports it left out come back at their device\'s next poll.' : 'Alerts come back on for the ports this rule turned off.'}
        confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}
