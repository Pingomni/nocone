import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Confirm } from './ui'
import { Drawer, DrawerDanger } from './Drawer'
import { api } from '../lib/api'
import type { Channel } from '../lib/types'

export interface EscalationStep { after_s: number; channel_ids: string[]; channel_names?: string[] }
export interface EscalationPolicy { id: string; name: string; steps: EscalationStep[]; repeat_s: number; rules: number }

const minutes = (s: number) => (s % 3600 === 0 ? `${s / 3600} h` : `${Math.round(s / 60)} min`)

export const describePolicy = (p: EscalationPolicy) =>
  p.steps.map(s => `after ${minutes(s.after_s)} ${s.channel_names?.length ? s.channel_names.join(', ') : 'nobody (its channels were deleted)'}`).join(', then ') +
  (p.repeat_s ? `, then again every ${minutes(p.repeat_s)}` : '')

export function usePolicies() {
  return useQuery({ queryKey: ['escalation-policies'], queryFn: () => api.get<EscalationPolicy[]>('/escalation-policies') })
}

/** Chooses what happens to an alert nobody acknowledges: nothing, or one of the tenant's chains. */
export function PolicySelect({ id, value, onChange }: { id?: string; value: string; onChange: (id: string) => void }) {
  const policies = usePolicies()
  return (
    <select id={id} className="input" value={value} onChange={e => onChange(e.target.value)}>
      <option value="">No escalation policy</option>
      {policies.data?.map(p => <option key={p.id} value={p.id}>{p.name}</option>)}
    </select>
  )
}

interface Draft { after: string; channels: string[] }

/** The tenant's escalation policies, with the editor for one. */
export function EscalationPolicies({ channels }: { channels: Channel[] }) {
  const queryClient = useQueryClient()
  const policies = usePolicies()
  const [open, setOpen] = useState<EscalationPolicy | 'new' | null>(null)
  const editing = open && open !== 'new' ? open : null
  const [name, setName] = useState('')
  const [steps, setSteps] = useState<Draft[]>([])
  const [repeat, setRepeat] = useState('0')
  const [deleting, setDeleting] = useState<EscalationPolicy | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['escalation-policies'] })

  function start(p: EscalationPolicy | 'new') {
    save.reset()
    setName(p === 'new' ? '' : p.name)
    setSteps(p === 'new' ? [{ after: '10', channels: [] }] : p.steps.map(s => ({ after: String(Math.round(s.after_s / 60)), channels: s.channel_ids })))
    setRepeat(p === 'new' ? '0' : String(Math.round(p.repeat_s / 60)))
    setOpen(p)
  }
  const save = useMutation({
    mutationFn: () => {
      const body = { name, repeat_s: Number(repeat) * 60, steps: steps.map(s => ({ after_s: Number(s.after) * 60, channel_ids: s.channels })) }
      return editing ? api.put(`/escalation-policies/${editing.id}`, body) : api.post('/escalation-policies', body)
    },
    onSuccess: () => { setOpen(null); refresh() },
  })
  const remove = useMutation({
    mutationFn: (p: EscalationPolicy) => api.delete(`/escalation-policies/${p.id}`),
    onSuccess: () => { setDeleting(null); setOpen(null); refresh(); queryClient.invalidateQueries({ queryKey: ['alert-rules'] }) },
    onError: () => setDeleting(null),
  })
  const change = (i: number, next: Partial<Draft>) => setSteps(steps.map((s, j) => (j === i ? { ...s, ...next } : s)))

  return (
    <section className="escalation">
      <div className="list-tools">
        <div>
          <h2 className="escalation-title">Escalation policies</h2>
          <p className="dim escalation-sub">What happens while nobody acknowledges an alert: who is told next, and when. Choose a policy on each alert rule that should follow it.</p>
        </div>
        <button type="button" className="btn" disabled={channels.length === 0} title={channels.length === 0 ? 'Add a channel first' : undefined} onClick={() => start('new')}><Plus size={15} aria-hidden="true" /> Add policy</button>
      </div>
      {policies.isError && <div className="notice" role="alert">{policies.error.message}</div>}
      {policies.data && (
        <ul className="slist" aria-label="Escalation policies">
          {policies.data.length === 0 && <li className="slist-empty">No policies. An unacknowledged alert is only repeated if its rule says so.</li>}
          {policies.data.map(p => (
            <li key={p.id} className="slist-row" onClick={() => start(p)}>
              <div><span className="slist-name">{p.name}</span><span className="slist-sub">{describePolicy(p).replace(/^./, c => c.toUpperCase())}</span></div>
              <div className="slist-facts">{p.rules === 0 ? 'Not used by any rule' : `Used by ${p.rules} ${p.rules === 1 ? 'rule' : 'rules'}`}</div>
              <div className="slist-flags" />
              <div className="slist-side" />
            </li>
          ))}
        </ul>
      )}
      <Drawer wide open={!!open} onClose={() => setOpen(null)} onSubmit={() => save.mutate()} title={editing ? editing.name : 'Add escalation policy'}
        sub="Each step is sent once, while the alert is firing and nobody has acknowledged it. A channel still keeps to its own lowest severity and on-call hours."
        footer={<><button className="btn primary" disabled={save.isPending}>{editing ? 'Save changes' : 'Add policy'}</button><button type="button" className="btn" onClick={() => setOpen(null)}>Cancel</button></>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Core network" /></label>
        {steps.map((step, i) => (
          <fieldset className="escalation-step" key={i}>
            <legend>Step {i + 1}</legend>
            <label className="field">After (minutes) <span className="hint">Counted from when the alert fired{i > 0 ? ', and later than the step before' : ''}.</span>
              <input className="input" required type="number" min={1} max={10080} value={step.after} onChange={e => change(i, { after: e.target.value })} /></label>
            <div className="field"><span>Tell</span>
              <div className="drawer-checks">
                {channels.map(c => (
                  <label className="check" key={c.id}><input type="checkbox" checked={step.channels.includes(c.id)} onChange={e => change(i, { channels: e.target.checked ? [...step.channels, c.id] : step.channels.filter(x => x !== c.id) })} /> {c.name}{!c.enabled && ' (off)'}</label>
                ))}
              </div>
            </div>
            {steps.length > 1 && <button type="button" className="btn small" onClick={() => setSteps(steps.filter((_, j) => j !== i))}><Trash2 size={13} aria-hidden="true" /> Remove step</button>}
          </fieldset>
        ))}
        {steps.length < 8 && <button type="button" className="btn" onClick={() => setSteps([...steps, { after: String(Number(steps[steps.length - 1]?.after ?? 0) + 20), channels: [] }])}><Plus size={15} aria-hidden="true" /> Add step</button>}
        <label className="field">After the last step, tell it again every (minutes) <span className="hint">0 is never. Otherwise at least 5, until someone acknowledges.</span>
          <input className="input" required type="number" min={0} max={10080} value={repeat} onChange={e => setRepeat(e.target.value)} /></label>
        {editing && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(editing)}>Delete policy</button></DrawerDanger>}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete policy ${deleting?.name}?`} body={deleting?.rules ? `${deleting.rules} ${deleting.rules === 1 ? 'rule uses' : 'rules use'} it, and will stop escalating.` : 'No rule uses it.'} confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </section>
  )
}
