import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { createPortal } from 'react-dom'
import { Drawer } from '../components/Drawer'
import { Confirm } from '../components/ui'
import { api } from '../lib/api'

type Match = 'person' | 'group' | 'everyone'
interface Named { id: string; name: string }
interface Rule { id: string; match: Match; value: string; label: string; tenant_id: string; tenant_name: string; role: 'admin' | 'operator' | 'viewer'; custom_role_id: string; scoped: boolean; group_ids: string[]; people: number }
interface RuleTenant extends Named { roles: Named[] | null; groups: Named[] | null }

const ROLE = { admin: 'Administrator', operator: 'Operator', viewer: 'Viewer' }
const who = (r: Rule) => (r.match === 'everyone' ? 'Everyone' : r.label || r.value)

// SignInRules says which tenants people get when they sign in through the identity provider. It is
// saved on its own, apart from the provider's settings, so its form lives in a drawer.
export function SignInRules({ microsoft }: { microsoft: boolean }) {
  const queryClient = useQueryClient()
  const data = useQuery({ queryKey: ['signin-access'], queryFn: () => api.get<{ rules: Rule[]; tenants: RuleTenant[] }>('/platform/signin-access') })
  const [adding, setAdding] = useState(false)
  const [match, setMatch] = useState<Match>('person')
  const [value, setValue] = useState('')
  const [label, setLabel] = useState('')
  const [tenantId, setTenantId] = useState('')
  const [role, setRole] = useState('viewer')
  const [scoped, setScoped] = useState(false)
  const [groups, setGroups] = useState<string[]>([])
  const [removing, setRemoving] = useState<Rule | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['signin-access'] })
  const tenants = data.data?.tenants ?? []
  const tenant = tenants.find(t => t.id === tenantId)
  const custom = role.startsWith('custom:')
  const add = useMutation({
    mutationFn: () => api.post('/platform/signin-access', {
      match, value: match === 'everyone' ? '' : value, label: match === 'group' ? label : '', tenant_id: tenantId,
      role: custom ? 'viewer' : role, custom_role_id: custom ? role.slice(7) : '', scoped: scoped && role !== 'admin', group_ids: scoped && role !== 'admin' ? groups : [],
    }),
    onSuccess: () => { setAdding(false); refresh() },
  })
  const remove = useMutation({ mutationFn: (r: Rule) => api.delete(`/platform/signin-access/${r.id}`), onSuccess: () => { setRemoving(null); refresh() }, onError: () => setRemoving(null) })
  const open = () => {
    add.reset()
    setMatch('person'); setValue(''); setLabel(''); setTenantId(tenants.length === 1 ? tenants[0].id : ''); setRole('viewer'); setScoped(false); setGroups([])
    setAdding(true)
  }
  const access = (r: Rule) => {
    const t = tenants.find(x => x.id === r.tenant_id)
    const name = r.custom_role_id ? t?.roles?.find(x => x.id === r.custom_role_id)?.name ?? 'Custom role' : ROLE[r.role]
    const limit = r.scoped ? r.group_ids.map(id => t?.groups?.find(g => g.id === id)?.name ?? 'deleted group').join(', ') : 'every device'
    return `${name}, ${limit}`
  }
  if (data.isPending) return <p role="status" className="loading">Loading…</p>
  if (data.isError) return <div className="notice" role="alert">{data.error.message}</div>
  return (
    <div className="saml-rules">
      <div className="saml-rules-head">
        <p className="dim">Rules are applied at every sign-in. Someone can match several, and then switches tenant from the user menu.</p>
        <button type="button" className="btn small" onClick={open}><Plus size={13} aria-hidden="true" /> Add rule</button>
      </div>
      {remove.isError && <div className="notice" role="alert">{remove.error.message}</div>}
      {data.data.rules.length === 0 ? <p className="saml-rules-empty">No rules, so everyone gets the default below.</p> : (
        <div className="tbl"><table>
          <thead><tr><th>Who</th><th>Tenant</th><th>Access</th><th className="num">People</th><th><span className="sr-label">Remove</span></th></tr></thead>
          <tbody>{data.data.rules.map(r => (
            <tr key={r.id}>
              <td><strong>{who(r)}</strong>{r.match === 'group' && <div className="dim saml-rule-id">Group {r.label ? r.value : ''}</div>}</td>
              <td>{r.tenant_name}</td><td>{access(r)}</td><td className="num">{r.people}</td>
              <td className="num"><button type="button" className="btn small" aria-label={`Remove the rule for ${who(r)} in ${r.tenant_name}`} onClick={() => setRemoving(r)}>Remove</button></td>
            </tr>))}</tbody>
        </table></div>
      )}
      {/* Outside the provider's form in the page, as one form can't hold another. */}
      {createPortal(<>
      <Drawer open={adding} onClose={() => setAdding(false)} title="Add an access rule" sub="It applies from their next sign-in."
        onSubmit={() => add.mutate()}
        footer={<><button className="btn primary" disabled={add.isPending}>Add rule</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
        {add.isError && <div className="flash" role="alert">{add.error.message}</div>}
        <label className="field">Who<select className="input" value={match} onChange={e => { setMatch(e.target.value as Match); if (e.target.value === 'everyone' && role === 'admin') setRole('viewer') }}>
          <option value="person">One person</option><option value="group">A group</option><option value="everyone">Everyone who signs in</option>
        </select></label>
        {match === 'person' && <label className="field">Username<input className="input" required spellCheck={false} autoCapitalize="none" autoComplete="off" value={value} onChange={e => setValue(e.target.value)} placeholder="ana@example.com" /><span className="hint">{microsoft ? 'Their user principal name in Microsoft Entra.' : 'The name the provider sends.'} They don't need to have signed in before.</span></label>}
        {match === 'group' && <>
          <label className="field">Group<input className="input mono" required spellCheck={false} autoComplete="off" value={value} onChange={e => setValue(e.target.value)} placeholder={microsoft ? '00000000-0000-0000-0000-000000000000' : 'noc-team'} /><span className="hint">{microsoft ? 'The group\'s Object ID in Entra, or an app role\'s value. The application must send groups: see the guide.' : 'Exactly as the provider sends it.'}</span></label>
          <label className="field">Name to show<input className="input" value={label} maxLength={100} onChange={e => setLabel(e.target.value)} placeholder="NOC team" /></label>
        </>}
        <label className="field">Tenant<select className="input" required value={tenantId} onChange={e => { setTenantId(e.target.value); setGroups([]); if (custom) setRole('viewer') }}>
          <option value="">Choose…</option>{tenants.map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
        </select></label>
        <label className="field">Role there<select className="input" value={role} onChange={e => setRole(e.target.value)}>
          <option value="viewer">Viewer (read only)</option><option value="operator">Operator</option>{match !== 'everyone' && <option value="admin">Administrator</option>}
          {tenant?.roles?.map(r => <option key={r.id} value={`custom:${r.id}`}>{r.name}</option>)}
        </select></label>
        {role !== 'admin' && <>
          <label className="field">Devices<select className="input" value={scoped ? 'some' : 'all'} onChange={e => setScoped(e.target.value === 'some')}><option value="all">Every device in the tenant</option><option value="some">Only some device groups</option></select></label>
          {scoped && (tenant?.groups?.length ? <fieldset className="field"><legend>Device groups</legend>{tenant.groups.map(g => <label key={g.id} className="ipam-check"><input type="checkbox" checked={groups.includes(g.id)} onChange={e => setGroups(e.target.checked ? [...groups, g.id] : groups.filter(x => x !== g.id))} /> {g.name}</label>)}</fieldset> : <p className="dim">{tenant ? 'That tenant has no device groups yet. Make one there first.' : 'Choose a tenant first.'}</p>)}
        </>}
      </Drawer>
      <Confirm open={!!removing} title={removing ? `Remove the rule for ${who(removing)}?` : ''} body="The access it gave is taken away now, and those people are signed out. Any other rule that matches them applies when they sign in again." confirm="Remove rule" busy={remove.isPending} onConfirm={() => removing && remove.mutate(removing)} onCancel={() => setRemoving(null)} />
      </>, document.body)}
    </div>
  )
}
