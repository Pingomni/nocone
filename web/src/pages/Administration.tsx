import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState } from 'react'
import { Drawer, DrawerDanger } from '../components/Drawer'
import { Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { CustomRole, TenantInfo } from '../lib/types'
import { brandName } from '../lib/brand'

export function Roles() {
  usePageTitle('Roles')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['roles'], queryFn: () => api.get<{ roles: CustomRole[]; permissions: Record<string, string>; order?: string[]; admin_permissions?: Record<string, boolean> }>('/roles') })
  const [open, setOpen] = useState<CustomRole | 'new' | null>(null)
  const [name, setName] = useState('')
  const [chosen, setChosen] = useState<string[]>([])
  const [deleting, setDeleting] = useState<CustomRole | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['roles'] })
  const editing = open && open !== 'new' ? open : null
  const save = useMutation({
    mutationFn: () => editing ? api.patch(`/roles/${editing.id}`, { name, permissions: chosen }) : api.post('/roles', { name, permissions: chosen }),
    onSuccess: () => { setOpen(null); refresh() },
  })
  const remove = useMutation({
    mutationFn: (role: CustomRole) => api.delete(`/roles/${role.id}`),
    onSuccess: () => { setDeleting(null); setOpen(null); refresh() },
    onError: () => setDeleting(null),
  })
  const all = list.data?.permissions ?? {}
  const ordered = (list.data?.order ?? Object.keys(all)).filter(id => id in all)
  const adminOnly = list.data?.admin_permissions ?? {}
  const everyday = ordered.filter(id => !adminOnly[id])
  const administrative = ordered.filter(id => adminOnly[id])
  const tick = (id: string) => (
    <label className="check" key={id}><input type="checkbox" checked={chosen.includes(id)} onChange={e => setChosen(e.target.checked ? [...chosen, id] : chosen.filter(p => p !== id))} /> {all[id]}</label>
  )
  function show(role: CustomRole | 'new') {
    save.reset()
    setName(role === 'new' ? '' : role.name)
    setChosen(role === 'new' ? [] : role.permissions)
    setOpen(role)
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Roles</h1>
          <p>A custom role adds actions to what a viewer can do. Users, roles, groups and notifications stay with administrators. Choose a role for someone on the Users page.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => show('new')}><Plus size={15} aria-hidden="true" /> Add role</button>
      </div>
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
      {list.data && (
        <ul className="slist" aria-label="Roles">
          {list.data.roles.length === 0 && <li className="slist-empty">No custom roles. Everyone is an administrator, operator or viewer.</li>}
          {list.data.roles.map(role => (
            <li key={role.id} className="slist-row" onClick={() => show(role)}>
              <div><span className="slist-name">{role.name}</span><span className="slist-sub">{role.permissions.length ? `Can also ${role.permissions.map(p => (list.data.permissions[p] ?? p).replace(/^./, c => c.toLowerCase())).join(', ')}` : 'Only what a viewer can do'}</span></div>
              <div className="slist-facts">{role.users === 0 ? 'Nobody has it yet' : `${count(role.users)} ${role.users === 1 ? 'person has' : 'people have'} it`}</div>
              <div className="slist-flags" />
              <div className="slist-side"><button type="button" className="btn small" onClick={e => { e.stopPropagation(); show(role) }}>Edit</button></div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={!!open} onClose={() => setOpen(null)} onSubmit={() => save.mutate()} title={editing ? editing.name : 'Add role'}
        sub="Everything a viewer can do, plus what's ticked."
        footer={<><button className="btn primary" disabled={save.isPending}>{editing ? 'Save changes' : 'Add role'}</button><button type="button" className="btn" onClick={() => setOpen(null)}>Cancel</button></>}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <label className="field">Name<input className="input" required autoFocus maxLength={64} value={name} onChange={e => setName(e.target.value)} placeholder="Night shift" /></label>
        <fieldset className="drawer-checks">
          <legend>Can also</legend>
          {everyday.map(tick)}
        </fieldset>
        {administrative.length > 0 && (
          <fieldset className="drawer-checks">
            <legend>Otherwise only administrators can</legend>
            {administrative.map(tick)}
          </fieldset>
        )}
        {editing && <DrawerDanger><button type="button" className="btn danger" onClick={() => setDeleting(editing)}>Delete role</button></DrawerDanger>}
      </Drawer>
      <Confirm open={!!deleting} title={`Delete role ${deleting?.name}?`} body="Its users stay, but can then only do what a viewer can." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

export function Tenants() {
  usePageTitle('Tenants')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['tenants'], queryFn: () => api.get<TenantInfo[]>('/platform/tenants') })
  const [adding, setAdding] = useState(false)
  const [open, setOpen] = useState<TenantInfo | null>(null)
  const [name, setName] = useState('')
  const [username, setUsername] = useState('')
  const [orgType, setOrgType] = useState('')
  const [made, setMade] = useState<{ name: string; username: string; password: string } | null>(null)
  const [suspending, setSuspending] = useState<TenantInfo | null>(null)
  const [deleting, setDeleting] = useState<TenantInfo | null>(null)
  const [typed, setTyped] = useState('')
  const [notice, setNotice] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['tenants'] })
  const create = useMutation({
    mutationFn: () => api.post<{ password: string }>('/platform/tenants', { name, username, org_type: orgType }),
    onSuccess: res => { setMade({ name, username, password: res.password }); refresh() },
  })
  const setSuspended = useMutation({
    mutationFn: ({ tenant, suspend }: { tenant: TenantInfo; suspend: boolean }) => api.post(`/platform/tenants/${tenant.id}/${suspend ? 'suspend' : 'resume'}`),
    onSuccess: (_d, v) => { setSuspending(null); setOpen(null); setNotice(v.suspend ? `${v.tenant.name} is suspended.` : `${v.tenant.name} is active again.`); refresh() },
    onError: () => setSuspending(null),
  })
  const setInternal = useMutation({
    mutationFn: ({ tenant, allowed }: { tenant: TenantInfo; allowed: boolean }) => api.put(`/platform/tenants/${tenant.id}/internal-targets`, { allowed }),
    onSuccess: (_d, v) => { setOpen({ ...v.tenant, internal_targets: v.allowed }); refresh() },
  })
  const remove = useMutation({
    mutationFn: (tenant: TenantInfo) => api.post<{ metrics_deleted: boolean }>(`/platform/tenants/${tenant.id}/delete`, { name: typed }),
    onSuccess: (res, tenant) => {
      setDeleting(null); setOpen(null); setTyped('')
      setNotice(res.metrics_deleted ? `${tenant.name} was deleted.` : `${tenant.name} was deleted, but the metric store couldn't be reached, so its graphs stay until they age out.`)
      refresh()
    },
  })
  function closeAdd() {
    setAdding(false); setMade(null); setName(''); setUsername(''); setOrgType(''); create.reset()
  }

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Tenants</h1>
          <p>Each tenant has its own devices, users and alerts, and can't see any other's.</p>
        </div>
        <button type="button" className="btn primary" onClick={() => { setNotice(''); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Add tenant</button>
      </div>
      {notice && <div className="saved" role="status" style={{ marginBottom: 12 }}>{notice}</div>}
      {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
      {setSuspended.isError && <div className="flash" role="alert">{setSuspended.error.message}</div>}
      {list.data && (
        <ul className="slist" aria-label="Tenants">
          {list.data.map(t => (
            <li key={t.id} className={t.suspended_at ? 'slist-row off' : 'slist-row'} onClick={() => setOpen(t)}>
              <div><span className="slist-name">{t.name}</span><span className="slist-sub">Since {new Date(t.created_at).toLocaleDateString(undefined, { year: 'numeric', month: 'short', day: 'numeric' })}</span></div>
              <div className="slist-facts">{count(t.users)} {t.users === 1 ? 'user' : 'users'}, {count(t.devices)} {t.devices === 1 ? 'device' : 'devices'}</div>
              <div className="slist-flags">{t.suspended_at && <span className="flag off">Suspended</span>}{t.internal_targets && <span className="flag warn">Reaches this server's network</span>}</div>
              <div className="slist-side"><button type="button" className="btn small" onClick={e => { e.stopPropagation(); setOpen(t) }}>Open</button></div>
            </li>
          ))}
        </ul>
      )}

      <TenantAccess tenants={list.data ?? []} />

      <Drawer open={adding} onClose={closeAdd} title={made ? `${made.name} is ready` : 'Add tenant'}
        sub={made ? 'Give its administrator this temporary password. It isn\'t shown again.' : 'It starts empty, with one administrator who adds the rest.'}
        onSubmit={made ? undefined : () => create.mutate()}
        footer={made ? <button type="button" className="btn primary" onClick={closeAdd}>Done</button> : <>
          <button className="btn primary" disabled={create.isPending}>Add tenant</button>
          <button type="button" className="btn" onClick={closeAdd}>Cancel</button>
        </>}>
        {create.isError && <div className="flash" role="alert">{create.error.message}</div>}
        {made ? (
          <>
            <div className="field">Administrator<div className="drawer-row"><span>{made.username}</span></div></div>
            <div className="field">Temporary password<pre className="token-box"><code>{made.password}</code></pre><span className="hint">They choose their own when they first sign in.</span></div>
          </>
        ) : (
          <>
            <label className="field">Tenant name<input className="input" required autoFocus maxLength={128} value={name} onChange={e => setName(e.target.value)} placeholder="Customer or department" /></label>
            <label className="field">Administrator's username<input className="input" required spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /><span className="hint">You get a temporary password for them next.</span></label>
            <label className="field">How they'll use {brandName()}<select className="input" value={orgType} onChange={e => setOrgType(e.target.value)}>
              <option value="">Let them choose</option>
              <option value="provider">Service provider, with customers</option>
              <option value="datacenter">Data centre, with projects</option>
            </select><span className="hint">Sets their words, customers or projects, and whether billing shows. They can change it.</span></label>
          </>
        )}
      </Drawer>

      <Drawer open={!!open} onClose={() => setOpen(null)} title={open?.name ?? ''} sub={open && (open.suspended_at ? `Suspended ${new Date(open.suspended_at).toLocaleDateString()}` : 'Active')}>
        {open && (
          <>
            <dl className="field-list">
              <div><dt>Users</dt><dd>{count(open.users)}</dd></div>
              <div><dt>Devices</dt><dd>{count(open.devices)}</dd></div>
              <div><dt>Since</dt><dd>{new Date(open.created_at).toLocaleDateString(undefined, { year: 'numeric', month: 'long', day: 'numeric' })}</dd></div>
            </dl>
            {setInternal.isError && <div className="flash" role="alert">{setInternal.error.message}</div>}
            <label className="check">
              <input type="checkbox" checked={open.internal_targets} disabled={setInternal.isPending} onChange={e => setInternal.mutate({ tenant: open, allowed: e.target.checked })} />
              Can monitor this server and its private network
            </label>
            <p className="hint" style={{ margin: 0 }}>For your own tenant only. Its devices, scans, gNMI and traceroutes may then reach this server's loopback addresses and its private network. A customer's tenant should never have this.</p>
            <DrawerDanger>
              {open.suspended_at ? (
                <>
                  <button type="button" className="btn" disabled={setSuspended.isPending} onClick={() => setSuspended.mutate({ tenant: open, suspend: false })}>Resume tenant</button>
                  <button type="button" className="btn danger" onClick={() => { setDeleting(open); setTyped(''); remove.reset() }}>Delete tenant</button>
                </>
              ) : <button type="button" className="btn danger" onClick={() => setSuspending(open)}>Suspend tenant</button>}
            </DrawerDanger>
            {!open.suspended_at && <p className="hint" style={{ margin: 0 }}>A tenant is suspended before it can be deleted.</p>}
          </>
        )}
      </Drawer>

      <Drawer open={!!deleting} onClose={() => setDeleting(null)} title={`Delete ${deleting?.name ?? ''}`} sub="This can't be undone."
        onSubmit={() => deleting && remove.mutate(deleting)}
        footer={<><button className="btn danger" disabled={remove.isPending || typed !== deleting?.name}>{remove.isPending ? 'Deleting…' : 'Delete tenant'}</button><button type="button" className="btn" onClick={() => setDeleting(null)}>Cancel</button></>}>
        {remove.isError && <div className="flash" role="alert">{remove.error.message}</div>}
        {deleting && <p style={{ margin: 0 }}>This permanently removes its {count(deleting.users)} users, {count(deleting.devices)} devices, alerts, history and graphs. Its audit records are kept.</p>}
        <label className="field">Type the tenant's name to confirm<input className="input" required autoComplete="off" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} /></label>
      </Drawer>
      <Confirm open={suspending !== null} title={`Suspend ${suspending?.name}?`} body="Its users are signed out and can't sign in. Polling, alerts and notifications stop. Its data is kept, and you can resume it at any time." confirm="Suspend tenant" busy={setSuspended.isPending} onConfirm={() => suspending && setSuspended.mutate({ tenant: suspending, suspend: true })} onCancel={() => setSuspending(null)} />
    </>
  )
}

interface TenantGrant {
  user_id: string
  username: string
  home_organization: string
  tenant_id: string
  tenant_organization: string
  role: 'admin' | 'operator' | 'viewer'
  created_by: string
  created_at: string
  by_rule: boolean
}

const GRANT_ROLES = [['viewer', 'Viewer'], ['operator', 'Operator'], ['admin', 'Administrator']] as const

// TenantAccess lets users into tenants other than their own, each with a role there.
function TenantAccess({ tenants }: { tenants: TenantInfo[] }) {
  const queryClient = useQueryClient()
  const grants = useQuery({ queryKey: ['tenant-access'], queryFn: () => api.get<TenantGrant[]>('/platform/tenant-access') })
  const [adding, setAdding] = useState(false)
  const [username, setUsername] = useState('')
  const [tenant, setTenant] = useState('')
  const [role, setRole] = useState<TenantGrant['role']>('viewer')
  const [revoking, setRevoking] = useState<TenantGrant | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['tenant-access'] })
  const grant = useMutation({
    mutationFn: () => api.post('/platform/tenant-access', { username, tenant_id: tenant, role }),
    onSuccess: () => { setUsername(''); setAdding(false); refresh() },
  })
  const revoke = useMutation({
    mutationFn: (g: TenantGrant) => api.delete(`/platform/tenant-access/${g.user_id}/${g.tenant_id}`),
    onSuccess: () => { setRevoking(null); refresh() },
    onError: () => setRevoking(null),
  })
  return (
    <section className="slist-section">
      <div className="page-head sub-head">
        <div>
          <h2>Access to other tenants</h2>
          <p>Let someone work in a tenant besides their own, such as a support engineer looking after several customers. They switch from their user menu, with the role given here.</p>
        </div>
        <button type="button" className="btn" onClick={() => { grant.reset(); setAdding(true) }}><Plus size={15} aria-hidden="true" /> Give access</button>
      </div>
      {grants.data && (
        <ul className="slist static" aria-label="Access to other tenants">
          {grants.data.length === 0 && <li className="slist-empty">Everyone works only in their own tenant.</li>}
          {grants.data.map(g => (
            <li key={g.user_id + g.tenant_id} className="slist-row">
              <div><span className="slist-name">{g.username}</span><span className="slist-sub">From {g.home_organization}</span></div>
              <div className="slist-facts">{GRANT_ROLES.find(([v]) => v === g.role)?.[1]} in {g.tenant_organization}</div>
              <div className="slist-flags">{g.by_rule && <span className="dim">By sign-in rule</span>}</div>
              <div className="slist-side"><span className="slist-when" title={g.created_by ? `Given by ${g.created_by}` : undefined}>{ago(g.created_at)}</span><button type="button" className="btn small" onClick={() => setRevoking(g)}>Remove</button></div>
            </li>
          ))}
        </ul>
      )}
      <Drawer open={adding} onClose={() => setAdding(false)} title="Give access to a tenant" sub="They keep their own tenant, and can switch to this one."
        onSubmit={() => grant.mutate()}
        footer={<><button className="btn primary" disabled={grant.isPending}>Give access</button><button type="button" className="btn" onClick={() => setAdding(false)}>Cancel</button></>}>
        {grant.isError && <div className="flash" role="alert">{grant.error.message}</div>}
        <label className="field">Username<input className="input" required autoFocus spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /><span className="hint">Of someone in any tenant.</span></label>
        <label className="field">Tenant<select className="input" required value={tenant} onChange={e => setTenant(e.target.value)}>
          <option value="">Choose…</option>
          {tenants.filter(t => !t.suspended_at).map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
        </select></label>
        <label className="field">Role there<select className="input" value={role} onChange={e => setRole(e.target.value as TenantGrant['role'])}>
          {GRANT_ROLES.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
        </select><span className="hint">Whatever their role at home.</span></label>
      </Drawer>
      <Confirm open={!!revoking} title={`Remove ${revoking?.username}'s access to ${revoking?.tenant_organization}?`} body="If they're working there now, they're moved back to their own tenant straight away." confirm="Remove access" busy={revoke.isPending} onConfirm={() => revoking && revoke.mutate(revoking)} onCancel={() => setRevoking(null)} />
    </section>
  )
}
