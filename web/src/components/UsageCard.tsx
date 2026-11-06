import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api } from '../lib/api'
import type { TenantProfile } from '../lib/profile'
import { Card } from './ui'

const TYPES: { id: Exclude<TenantProfile['org_type'], ''>; title: string; text: string; words: string; billing: boolean }[] = [
  { id: 'isp', title: 'Internet provider', text: 'Subscribers and business customers on your access and core network.', words: 'Customers', billing: true },
  { id: 'datacenter', title: 'Data centre or colocation', text: 'Customers in your racks, on your ports and cross-connects.', words: 'Customers', billing: true },
  { id: 'hosting', title: 'Hosting platform', text: 'Customers on your VLANs, subnets and servers.', words: 'Customers', billing: true },
  { id: 'company', title: 'Company network', text: 'Your own network, such as a bank’s or an enterprise’s, organized by project or department.', words: 'Projects', billing: false },
]

// How this tenant uses NOCOne: the type sets its words and parts, and each can be changed on its own.
export function UsageCard() {
  const queryClient = useQueryClient()
  const saved = useQuery({ queryKey: ['tenant-profile'], queryFn: () => api.get<TenantProfile>('/tenant/profile') })
  const [draft, setDraft] = useState<TenantProfile | null>(null)
  const p = draft ?? saved.data
  const save = useMutation({
    mutationFn: (next: TenantProfile) => api.put<TenantProfile>('/tenant/profile', next),
    onSuccess: next => { queryClient.setQueryData(['tenant-profile'], next); setDraft(null); window.location.reload() },
  })
  if (!p) return null
  const set = (change: Partial<TenantProfile>) => { save.reset(); setDraft({ ...p, ...change }) }
  const chosen = TYPES.find(t => t.id === p.org_type)
  const defaults = chosen ?? TYPES[0]
  return (
    <Card title="How you use NOCOne">
      <form className="form" onSubmit={e => { e.preventDefault(); save.mutate(p) }}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <fieldset className="usage-types">
          <legend className="sr-label">How you use NOCOne</legend>
          {TYPES.map(t => (
            <label key={t.id} className={p.org_type === t.id ? 'rule-choice on' : 'rule-choice'}>
              <input type="radio" name="org_type" checked={p.org_type === t.id} onChange={() => set({ org_type: t.id })} />
              <span className="rule-choice-title">{t.title}</span>
              <span className="rule-choice-text">{t.text}</span>
            </label>
          ))}
        </fieldset>
        <div className="row even">
          <label className="field">What you call one<input className="input" maxLength={32} value={p.custom_singular} onChange={e => set({ custom_singular: e.target.value })} placeholder={defaults.words.replace(/s$/, '')} /></label>
          <label className="field">And many<input className="input" maxLength={32} value={p.custom_plural} onChange={e => set({ custom_plural: e.target.value })} placeholder={defaults.words} /><span className="hint">Such as Department and Departments. Leave both empty for {defaults.words.toLowerCase()}.</span></label>
        </div>
        <label className="check"><input type="checkbox" checked={p.custom_billing ?? defaults.billing} onChange={e => set({ custom_billing: e.target.checked === defaults.billing ? null : e.target.checked })} /> Traffic billing<span className="hint">95th percentile and quota bills. {defaults.billing ? 'Turn it off if you don’t bill for traffic.' : 'Useful to check a carrier’s invoice against what you measured.'}</span></label>
        <div className="form-actions">
          <button className="btn primary" disabled={!draft || !p.org_type || save.isPending}>{save.isPending ? 'Saving…' : 'Save'}</button>
          {save.isSuccess && !draft && <span className="saved" role="status">Saved. NOCOne now says {p.plural.toLowerCase()}.</span>}
        </div>
      </form>
    </Card>
  )
}
