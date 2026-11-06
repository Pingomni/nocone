import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState, type FormEvent } from 'react'
import { Card, Confirm, usePageTitle } from '../components/ui'
import { api } from '../lib/api'
import { ago, count } from '../lib/format'
import type { CustomRole, TenantInfo } from '../lib/types'

export function Roles() {
  usePageTitle('Roles')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['roles'], queryFn: () => api.get<{ roles: CustomRole[]; permissions: Record<string, string> }>('/roles') })
  const [editing, setEditing] = useState<CustomRole | null>(null)
  const [name, setName] = useState('')
  const [chosen, setChosen] = useState<string[]>([])
  const [error, setError] = useState('')
  const [deleting, setDeleting] = useState<CustomRole | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['roles'] })
  const clear = () => { setEditing(null); setName(''); setChosen([]); setError('') }
  const save = useMutation({
    mutationFn: () => editing ? api.patch(`/roles/${editing.id}`, { name, permissions: chosen }) : api.post('/roles', { name, permissions: chosen }),
    onSuccess: () => { clear(); refresh() },
    onError: e => setError(e.message),
  })
  const remove = useMutation({
    mutationFn: (role: CustomRole) => api.delete(`/roles/${role.id}`),
    onSuccess: () => { setDeleting(null); refresh() },
    onError: e => { setDeleting(null); setError(e.message) },
  })
  const permissions = Object.entries(list.data?.permissions ?? {})

  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    save.mutate()
  }

  return (
    <>
      <div className="head"><h1>Roles<span className="sub">A custom role adds actions to what a viewer can do. Users, roles, groups and notification channels stay with administrators.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {list.isPending && <p role="status" className="loading">Loading…</p>}
          {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
          {list.data?.roles.length === 0 && <p className="dim">No custom roles yet. Add one below, then choose it on the Users page.</p>}
          {!!list.data?.roles.length && (
            <div className="tbl">
              <table>
                <thead><tr><th>Role</th><th>Can</th><th className="num">Users</th><th /></tr></thead>
                <tbody>
                  {list.data.roles.map(role => (
                    <tr key={role.id}>
                      <td className="nw"><strong>{role.name}</strong></td>
                      <td>{role.permissions.map(p => list.data.permissions[p] ?? p).join('; ') || <span className="dim">Only what a viewer can do</span>}</td>
                      <td className="num">{count(role.users)}</td>
                      <td className="table-actions"><div className="actions">
                        <button className="btn small" onClick={() => { setEditing(role); setName(role.name); setChosen(role.permissions); setError('') }}>Edit</button>
                        <button className="btn small" onClick={() => setDeleting(role)}>Delete</button>
                      </div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        <Card className="s12" title={editing ? `Edit ${editing.name}` : 'Add a role'}>
          <form className="form" onSubmit={submit}>
            {error && <div className="flash" role="alert">{error}</div>}
            <label className="field">Name<input className="input" required maxLength={64} value={name} onChange={e => setName(e.target.value)} /></label>
            <fieldset className="field" style={{ border: 0, padding: 0, margin: 0 }}>
              <legend>Can also</legend>
              {permissions.map(([id, text]) => (
                <label className="check" key={id}><input type="checkbox" checked={chosen.includes(id)} onChange={e => setChosen(e.target.checked ? [...chosen, id] : chosen.filter(p => p !== id))} /> {text}</label>
              ))}
            </fieldset>
            <div className="form-actions">
              <button className="btn primary" disabled={save.isPending}>{editing ? 'Save changes' : 'Add role'}</button>
              {editing && <button type="button" className="btn" onClick={clear}>Cancel</button>}
            </div>
          </form>
        </Card>
      </div>
      <Confirm open={!!deleting} title={`Delete role ${deleting?.name}?`} body="Its users stay, but can then only do what a viewer can." confirm="Delete" busy={remove.isPending} onConfirm={() => deleting && remove.mutate(deleting)} onCancel={() => setDeleting(null)} />
    </>
  )
}

export function Tenants() {
  usePageTitle('Tenants')
  const queryClient = useQueryClient()
  const list = useQuery({ queryKey: ['tenants'], queryFn: () => api.get<TenantInfo[]>('/platform/tenants') })
  const [name, setName] = useState('')
  const [username, setUsername] = useState('')
  const [made, setMade] = useState<{ username: string; password: string } | null>(null)
  const [error, setError] = useState('')
  const create = useMutation({
    mutationFn: () => api.post<{ password: string }>('/platform/tenants', { name, username }),
    onSuccess: res => { setMade({ username, password: res.password }); setName(''); setUsername(''); setError(''); queryClient.invalidateQueries({ queryKey: ['tenants'] }) },
    onError: e => setError(e.message),
  })

  const [suspending, setSuspending] = useState<TenantInfo | null>(null)
  const [deleting, setDeleting] = useState<TenantInfo | null>(null)
  const [typed, setTyped] = useState('')
  const [listError, setListError] = useState('')
  const [notice, setNotice] = useState('')
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['tenants'] })
  const setSuspended = useMutation({
    mutationFn: ({ tenant, suspend }: { tenant: TenantInfo; suspend: boolean }) => api.post(`/platform/tenants/${tenant.id}/${suspend ? 'suspend' : 'resume'}`),
    onSuccess: () => { setSuspending(null); setListError(''); refresh() },
    onError: e => { setSuspending(null); setListError(e.message) },
  })
  const remove = useMutation({
    mutationFn: (tenant: TenantInfo) => api.post<{ metrics_deleted: boolean }>(`/platform/tenants/${tenant.id}/delete`, { name: typed }),
    onSuccess: (res, tenant) => {
      setDeleting(null)
      setTyped('')
      setListError('')
      setNotice(res.metrics_deleted ? `${tenant.name} was deleted.` : `${tenant.name} was deleted, but the metric store couldn't be reached, so its graphs stay until they age out.`)
      refresh()
    },
    onError: e => setListError(e.message),
  })

  function submit(event: FormEvent) {
    event.preventDefault()
    setMade(null)
    setError('')
    create.mutate()
  }

  return (
    <>
      <div className="head"><h1>Tenants<span className="sub">Each tenant has its own devices, users and alerts, and can't see any other's.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {list.isPending && <p role="status" className="loading">Loading…</p>}
          {list.isError && <div className="notice" role="alert">{list.error.message}</div>}
          {listError && <div className="notice" role="alert">{listError}</div>}
          {notice && <div className="flash" role="status" style={{ marginBottom: 14 }}>{notice}</div>}
          {list.data && (
            <div className="tbl">
              <table>
                <thead><tr><th>Tenant</th><th>Status</th><th className="num">Users</th><th className="num">Devices</th><th /></tr></thead>
                <tbody>
                  {list.data.map(t => (
                    <tr key={t.id}>
                      <td><strong>{t.name}</strong></td>
                      <td>{t.suspended_at ? `Suspended ${new Date(t.suspended_at).toLocaleDateString()}` : 'Active'}</td>
                      <td className="num">{count(t.users)}</td>
                      <td className="num">{count(t.devices)}</td>
                      <td className="table-actions"><div className="actions">
                        {t.suspended_at
                          ? <>
                              <button className="btn small" disabled={setSuspended.isPending} onClick={() => setSuspended.mutate({ tenant: t, suspend: false })}>Resume</button>
                              <button className="btn small danger" onClick={() => { setDeleting(t); setTyped(''); setListError('') }}>Delete</button>
                            </>
                          : <button className="btn small" onClick={() => setSuspending(t)}>Suspend</button>}
                      </div></td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        {deleting && (
          <Card className="s12" title={`Delete ${deleting.name}`} note="This can't be undone.">
            <form className="form" onSubmit={e => { e.preventDefault(); remove.mutate(deleting) }}>
              <p>This permanently removes its {count(deleting.users)} users, {count(deleting.devices)} devices, alerts, history and graphs. Its audit records are kept.</p>
              <label className="field">Type the tenant's name to confirm<input className="input" required autoComplete="off" spellCheck={false} value={typed} onChange={e => setTyped(e.target.value)} /></label>
              <div className="form-actions">
                <button className="btn danger" disabled={remove.isPending || typed !== deleting.name}>{remove.isPending ? 'Deleting…' : 'Delete tenant'}</button>
                <button className="btn" type="button" onClick={() => setDeleting(null)}>Cancel</button>
              </div>
            </form>
          </Card>
        )}
        <Card className="s12" title="Add a tenant">
          <form className="form" onSubmit={submit}>
            {error && <div className="flash" role="alert">{error}</div>}
            {made && (
              <div className="notice" role="status">
                Created. Give {made.username} this temporary password, which isn't shown again. They choose their own when they first sign in.
                <pre className="secret"><code>{made.password}</code></pre>
              </div>
            )}
            <div className="row even">
              <label className="field">Tenant name<input className="input" required maxLength={128} value={name} onChange={e => setName(e.target.value)} /></label>
              <label className="field">Administrator's username<input className="input" required spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /></label>
            </div>
            <div className="form-actions"><button className="btn primary" disabled={create.isPending}>Add tenant</button></div>
          </form>
        </Card>
        <TenantAccess tenants={list.data ?? []} />
      </div>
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
}

const GRANT_ROLES = [['viewer', 'Viewer'], ['operator', 'Operator'], ['admin', 'Administrator']] as const

// TenantAccess lets users into tenants other than their own, each with a role there.
function TenantAccess({ tenants }: { tenants: TenantInfo[] }) {
  const queryClient = useQueryClient()
  const grants = useQuery({ queryKey: ['tenant-access'], queryFn: () => api.get<TenantGrant[]>('/platform/tenant-access') })
  const [username, setUsername] = useState('')
  const [tenant, setTenant] = useState('')
  const [role, setRole] = useState<TenantGrant['role']>('viewer')
  const [revoking, setRevoking] = useState<TenantGrant | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['tenant-access'] })
  const grant = useMutation({
    mutationFn: () => api.post('/platform/tenant-access', { username, tenant_id: tenant, role }),
    onSuccess: () => { setUsername(''); refresh() },
  })
  const revoke = useMutation({
    mutationFn: (g: TenantGrant) => api.delete(`/platform/tenant-access/${g.user_id}/${g.tenant_id}`),
    onSuccess: () => { setRevoking(null); refresh() },
    onError: () => setRevoking(null),
  })
  return (
    <Card className="s12" title="Access to other tenants">
      <p className="dim">Let someone work in a tenant besides their own, such as a support engineer looking after several customers. They choose the tenant from their user menu, and have the role given here, whatever their role at home.</p>
      <form className="form" onSubmit={e => { e.preventDefault(); grant.mutate() }}>
        {grant.isError && <div className="flash" role="alert">{grant.error.message}</div>}
        <div className="row even">
          <label className="field">Username<input className="input" required spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /></label>
          <label className="field">Tenant<select className="input" required value={tenant} onChange={e => setTenant(e.target.value)}>
            <option value="">Choose…</option>
            {tenants.filter(t => !t.suspended_at).map(t => <option key={t.id} value={t.id}>{t.name}</option>)}
          </select></label>
          <label className="field">Role there<select className="input" value={role} onChange={e => setRole(e.target.value as TenantGrant['role'])}>
            {GRANT_ROLES.map(([value, label]) => <option key={value} value={value}>{label}</option>)}
          </select></label>
        </div>
        <div className="form-actions"><button className="btn primary" disabled={grant.isPending}>Give access</button></div>
      </form>
      {grants.data?.length === 0 && <p className="dim">Nobody has access to a tenant besides their own.</p>}
      {!!grants.data?.length && (
        <div className="tbl">
          <table>
            <thead><tr><th>User</th><th>From</th><th>Can work in</th><th>As</th><th>Given</th><th /></tr></thead>
            <tbody>
              {grants.data.map(g => (
                <tr key={g.user_id + g.tenant_id}>
                  <td>{g.username}</td>
                  <td>{g.home_organization}</td>
                  <td>{g.tenant_organization}</td>
                  <td>{GRANT_ROLES.find(([v]) => v === g.role)?.[1]}</td>
                  <td className="nw" title={g.created_by ? `By ${g.created_by}` : undefined}>{ago(g.created_at)}</td>
                  <td><button className="btn" onClick={() => setRevoking(g)}>Remove</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Confirm open={!!revoking} title={`Remove ${revoking?.username}'s access to ${revoking?.tenant_organization}?`} body="If they're working there now, they're moved back to their own tenant straight away." confirm="Remove access" busy={revoke.isPending} onConfirm={() => revoking && revoke.mutate(revoking)} onCancel={() => setRevoking(null)} />
    </Card>
  )
}
