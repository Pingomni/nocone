import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState, type FormEvent } from 'react'
import { Link } from 'react-router-dom'
import { Drawer } from '../components/Drawer'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { AlertTabs } from './Alerts'

interface AlertVariable { id: string; name: string; value: string; description: string; devices: number }

// Variables let one rule use a different limit on each device: a condition written "is above
// {$CPU_HIGH}" takes the device's own CPU_HIGH field when it has one, and this default when not.
export function AlertVariables({ canWrite, isAdmin }: { canWrite: boolean; isAdmin: boolean }) {
  usePageTitle('Variables')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['alert-variables'], queryFn: () => api.get<AlertVariable[]>('/alert-variables') })
  const [editing, setEditing] = useState<AlertVariable | 'new' | null>(null)
  const [deleting, setDeleting] = useState<AlertVariable | null>(null)
  const [form, setForm] = useState({ name: '', value: '', description: '' })
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['alert-variables'] })
  const open = (v: AlertVariable | 'new') => {
    setEditing(v)
    setForm(v === 'new' ? { name: '', value: '', description: '' } : { name: v.name, value: v.value, description: v.description })
    save.reset()
  }
  const save = useMutation({
    mutationFn: () => (editing && editing !== 'new' ? api.put(`/alert-variables/${editing.id}`, form) : api.post('/alert-variables', form)),
    onSuccess: () => { setEditing(null); refresh() },
  })
  const remove = useMutation({ mutationFn: (v: AlertVariable) => api.delete(`/alert-variables/${v.id}`), onSuccess: () => { setDeleting(null); refresh() } })
  const submit = (e?: FormEvent) => { e?.preventDefault(); save.mutate() }
  return (
    <AlertTabs title="Variables" sub="Limits that each device can set for itself. A rule says {$NAME} where a number would go." isAdmin={isAdmin}>
      <section className="panel variables-how">
        <h2 className="panel-title">How a variable is filled in</h2>
        <ol>
          <li>Write <code>{'{$CPU_HIGH}'}</code> as the value in a rule's condition, such as <em>Processor use is above {'{$CPU_HIGH}'}</em>.</li>
          <li>For each device, the rule uses that device's own field named <strong>CPU_HIGH</strong>, if it has a value. Add the field under <Link to="/settings/device-fields">Settings, Device fields</Link>, and fill it in on the devices that need their own limit.</li>
          <li>Every other device uses the default set here. A device with neither is left out of the condition.</li>
        </ol>
      </section>
      {canWrite && <div className="list-tools"><span /><button type="button" className="btn primary" onClick={() => open('new')}><Plus size={15} aria-hidden="true" /> Add variable</button></div>}
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {list.data && (
        <ul className="slist" aria-label="Variables">
          {list.data.length === 0 && <li className="slist-empty">No variables yet. Add one, such as CPU_HIGH with a default of 90.</li>}
          {list.data.map(v => (
            <li key={v.id} className="slist-row" onClick={() => canWrite && open(v)}>
              <div><span className="slist-name mono">{`{$${v.name}}`}</span><span className="slist-sub">{v.description || 'No description'}</span></div>
              <div className="slist-facts">Default {v.value}</div>
              <div className="slist-flags">{v.devices > 0 && <span className="flag">{v.devices === 1 ? '1 device sets its own' : `${v.devices} devices set their own`}</span>}</div>
              <div className="slist-side">{canWrite && <button type="button" className="btn small" onClick={e => { e.stopPropagation(); open(v) }}>Edit</button>}</div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={!!editing} onClose={() => setEditing(null)} onSubmit={submit} title={editing === 'new' ? 'Add variable' : `{$${form.name}}`}
        sub="A limit rules can use, which a device can set for itself in a field of the same name."
        footer={<>
          <button className="btn primary" disabled={save.isPending}>{editing === 'new' ? 'Add variable' : 'Save changes'}</button>
          <button type="button" className="btn" onClick={() => setEditing(null)}>Cancel</button>
          {editing && editing !== 'new' && <button type="button" className="btn danger" style={{ marginLeft: 'auto' }} onClick={() => { setDeleting(editing); setEditing(null) }}>Delete</button>}
        </>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name <span className="hint">Letters, digits, dots and underscores. Rules write it as {'{$NAME}'}, and a device field with the same name overrides it.</span>
          <input className="input mono" required maxLength={40} spellCheck={false} placeholder="CPU_HIGH" value={form.name} onChange={e => setForm({ ...form, name: e.target.value.toUpperCase() })} /></label>
        <label className="field">Default value <span className="hint">For devices that don't set their own.</span>
          <input className="input" required maxLength={200} placeholder="90" value={form.value} onChange={e => setForm({ ...form, value: e.target.value })} /></label>
        <label className="field">What it is for <span className="hint">Optional.</span>
          <input className="input" maxLength={300} placeholder="Processor use to alert at" value={form.description} onChange={e => setForm({ ...form, description: e.target.value })} /></label>
      </Drawer>
      <Confirm open={!!deleting} title={`Delete {$${deleting?.name}}?`} body="Rules that use it stop holding on devices that don't set their own value." confirm="Delete variable" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </AlertTabs>
  )
}
