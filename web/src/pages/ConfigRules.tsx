import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { Confirm, Status, usePageTitle } from '../components/ui'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'

interface Rule { id: string; name: string; kind: 'require' | 'forbid'; match: 'text' | 'regex'; pattern: string; group_id: string; group: string; enabled: boolean; failing: number }
interface Finding { rule_id: string; rule: string; kind: string; device_id: string; device_name: string; line: number; since: string }
interface Preview { checked: number; failing: number; devices: string[] }

function Editor({ rule, groups, onClose }: { rule: Rule | null; groups: { id: string; name: string }[]; onClose: () => void }) {
  const queryClient = useQueryClient()
  const [name, setName] = useState(rule?.name ?? '')
  const [kind, setKind] = useState<Rule['kind']>(rule?.kind ?? 'forbid')
  const [match, setMatch] = useState<Rule['match']>(rule?.match ?? 'text')
  const [pattern, setPattern] = useState(rule?.pattern ?? '')
  const [group, setGroup] = useState(rule?.group_id ?? '')
  const [deleting, setDeleting] = useState(false)
  const body = () => ({ name, kind, match, pattern, group_id: group, enabled: rule?.enabled ?? true })
  const refresh = () => { queryClient.invalidateQueries({ queryKey: ['config-rules'] }); queryClient.invalidateQueries({ queryKey: ['config-findings'] }) }
  const save = useMutation({ mutationFn: () => (rule ? api.put(`/config-rules/${rule.id}`, body()) : api.post('/config-rules', body())), onSuccess: () => { refresh(); onClose() } })
  const remove = useMutation({ mutationFn: () => api.delete(`/config-rules/${rule?.id}`), onSuccess: () => { refresh(); onClose() } })
  // What the rule would find on the configurations stored now, as it is typed.
  const [preview, setPreview] = useState<Preview | null>(null)
  const [previewError, setPreviewError] = useState('')
  useEffect(() => {
    if (!pattern.trim()) { setPreview(null); setPreviewError(''); return }
    let live = true
    const timer = setTimeout(() => {
      api.post<Preview>('/config-rules/preview', { kind, match, pattern, group_id: group })
        .then(p => { if (live) { setPreview(p); setPreviewError('') } })
        .catch(e => { if (live) { setPreview(null); setPreviewError(e.message) } })
    }, 300)
    return () => { live = false; clearTimeout(timer) }
  }, [kind, match, pattern, group])
  return (
    <Drawer open onClose={onClose} onSubmit={() => save.mutate()} title={rule ? rule.name : 'Add configuration rule'}
      sub="Checked against each device's latest backed-up configuration, one line at a time."
      footer={<><button className="btn primary" disabled={save.isPending}>{rule ? 'Save changes' : 'Add rule'}</button><button type="button" className="btn" onClick={onClose}>Cancel</button></>}>
      {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
      <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="No telnet" /></label>
      <fieldset className="rule-action">
        <legend>The configuration</legend>
        <label className={kind === 'forbid' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="config-kind" checked={kind === 'forbid'} onChange={() => setKind('forbid')} />
          <span className="rule-choice-title">Must not have this line</span>
          <span className="rule-choice-text">A device with a matching line breaks the rule.</span>
        </label>
        <label className={kind === 'require' ? 'rule-choice on' : 'rule-choice'}>
          <input type="radio" name="config-kind" checked={kind === 'require'} onChange={() => setKind('require')} />
          <span className="rule-choice-title">Must have this line</span>
          <span className="rule-choice-text">A device with no matching line breaks the rule.</span>
        </label>
      </fieldset>
      <div className="row">
        <label className="field" style={{ maxWidth: 200 }}>Match<select className="input" value={match} onChange={e => setMatch(e.target.value as Rule['match'])}>
          <option value="text">Plain text</option>
          <option value="regex">Regular expression</option>
        </select></label>
        <label className="field" style={{ flex: 1 }}>{match === 'text' ? 'Text in the line' : 'Expression, tried on each line'}
          <input className="input mono" required spellCheck={false} maxLength={300} value={pattern} onChange={e => setPattern(e.target.value)} placeholder={match === 'text' ? 'snmp-server community public' : '^\\s*transport input .*telnet'} /></label>
      </div>
      <p className="hint">{match === 'text' ? 'Found anywhere in a line, whatever its case.' : 'RE2 syntax. ^ and $ are the start and end of a line.'}</p>
      <label className="field">For<select className="input" value={group} onChange={e => setGroup(e.target.value)}>
        <option value="">Every device with a backup</option>
        {groups.map(g => <option key={g.id} value={g.id}>The group {g.name}</option>)}
      </select></label>
      {previewError && <div className="flash" role="alert">{previewError}</div>}
      {preview && (
        <div className="rule-preview" role="status">
          {preview.checked === 0 ? 'No configurations are backed up yet to try it on.'
            : preview.failing === 0 ? `All ${count(preview.checked)} backed-up devices pass.`
            : <>{count(preview.failing)} of {count(preview.checked)} backed-up devices would break it: {preview.devices.join(', ')}{preview.failing > preview.devices.length ? ' and more' : ''}.</>}
        </div>
      )}
      {rule && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(true)}>Delete rule</button></DrawerDanger>}
      <Confirm open={deleting} title={`Delete ${rule?.name}?`} body="Its findings and their alerts clear." confirm="Delete" busy={remove.isPending} onConfirm={() => remove.mutate()} onCancel={() => setDeleting(false)} />
    </Drawer>
  )
}

export function ConfigRules({ canManage, canGroups }: { canManage: boolean; canGroups: boolean }) {
  usePageTitle('Configuration rules')
  const queryClient = useQueryClient()
  const rules = useQuery({ queryKey: ['config-rules'], queryFn: () => api.get<Rule[]>('/config-rules'), refetchInterval: 60_000 })
  const findings = useQuery({ queryKey: ['config-findings'], queryFn: () => api.get<Finding[]>('/config-rules/findings'), refetchInterval: 60_000 })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<{ id: string; name: string }[]>('/groups'), enabled: canGroups })
  const [open, setOpen] = useState<Rule | 'new' | null>(null)
  const toggle = useMutation({
    mutationFn: (r: Rule) => api.put(`/config-rules/${r.id}`, { ...r, enabled: !r.enabled }),
    onSuccess: () => { queryClient.invalidateQueries({ queryKey: ['config-rules'] }); queryClient.invalidateQueries({ queryKey: ['config-findings'] }) },
  })
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Configuration rules</h1>
          <p>What every device's configuration must have, or must not. Each backed-up configuration is checked when it changes; a device that breaks a rule raises the alert "Configuration breaks a rule" until it is put right.</p>
        </div>
        {canManage && <button type="button" className="btn primary" onClick={() => setOpen('new')}><Plus size={15} aria-hidden="true" /> Add rule</button>}
      </div>
      {rules.isError && <div className="notice" role="alert">{rules.error.message}</div>}
      {toggle.isError && <div className="flash" role="alert">{toggle.error.message}</div>}
      {rules.data && (
        <ul className="slist" aria-label="Configuration rules">
          {rules.data.length === 0 && <li className="slist-empty">No rules. Configurations are backed up and compared with their earlier versions, but not checked against anything.</li>}
          {rules.data.map(r => (
            <li key={r.id} className={r.enabled ? 'slist-row' : 'slist-row off'} onClick={() => canManage && setOpen(r)}>
              <div><span className="slist-name">{r.name}</span><span className="slist-sub">{r.kind === 'forbid' ? 'Must not have' : 'Must have'} <span className="mono">{r.pattern}</span>{r.match === 'regex' ? ' (expression)' : ''}, {r.group ? `in the group ${r.group}` : 'on every device'}</span></div>
              <div className="slist-facts">{!r.enabled ? 'Not checked' : r.failing === 0 ? 'Every device passes' : `${count(r.failing)} ${r.failing === 1 ? 'device breaks' : 'devices break'} it`}</div>
              <div className="slist-flags">{!r.enabled ? <Status kind="off">Off</Status> : r.failing > 0 ? <Status kind="serious">Broken</Status> : <Status kind="good">Kept</Status>}</div>
              <div className="slist-side">{canManage && <button type="button" className="btn small" disabled={toggle.isPending} onClick={e => { e.stopPropagation(); toggle.mutate(r) }}>{r.enabled ? 'Turn off' : 'Turn on'}</button>}</div>
            </li>
          ))}
        </ul>
      )}
      {findings.data && findings.data.length > 0 && (
        <>
          <h2 className="escalation-title actions-history">Devices breaking a rule now</h2>
          <ul className="slist static" aria-label="Findings">
            {findings.data.map(f => (
              <li key={f.rule_id + f.device_id} className="slist-row">
                <div><Link className="slist-name" to={`/devices/${f.device_id}`}>{f.device_name}</Link><span className="slist-sub">{f.rule}: {f.kind === 'forbid' ? `line ${f.line} must not be there` : 'a required line is missing'}</span></div>
                <div className="slist-facts">Since {ago(f.since)}</div>
                <div className="slist-flags" />
                <div className="slist-side" />
              </li>
            ))}
          </ul>
        </>
      )}
      {open && <Editor key={open === 'new' ? 'new' : open.id} rule={open === 'new' ? null : open} groups={groups.data ?? []} onClose={() => setOpen(null)} />}
    </>
  )
}
