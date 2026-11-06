import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Card, Confirm, Status, usePageTitle } from '../components/ui'
import { api, type User } from '../lib/api'
import { ago } from '../lib/format'
import { deviceName, type AccessEntry, type Account, type CustomRole, type Device, type DeviceGroup } from '../lib/types'

const ROLES = [['admin', 'Administrator'], ['operator', 'Operator'], ['viewer', 'Viewer']] as const

function RoleSelect({ value, onChange, disabled, label, custom = [] }: { value: string; onChange: (role: Account['role']) => void; disabled?: boolean; label?: string; custom?: CustomRole[] }) {
  return (
    <select className="input compact" aria-label={label} disabled={disabled} value={value} onChange={e => onChange(e.target.value as Account['role'])}>
      {ROLES.map(([role, text]) => <option key={role} value={role}>{text}</option>)}
      {custom.map(role => <option key={role.id} value={`custom:${role.id}`}>{role.name}</option>)}
    </select>
  )
}

function PasswordDialog({ user, onClose, onSaved }: { user: Account | null; onClose: () => void; onSaved: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const reset = useMutation({
    mutationFn: () => api.post(`/users/${user?.id}/password`, { password }),
    onSuccess: () => { setPassword(''); setError(''); onSaved() },
    onError: e => setError(e.message),
  })
  useEffect(() => {
    if (user) ref.current?.showModal()
    else ref.current?.close()
  }, [user])
  return (
    <dialog ref={ref} onCancel={onClose}>
      <h2>Reset password for {user?.username}</h2>
      <form className="form" onSubmit={e => { e.preventDefault(); reset.mutate() }}>
        {error && <div className="flash" role="alert">{error}</div>}
        <label className="field">Temporary password <span className="hint">At least 12 characters. They must change it at next sign-in, and their sessions end now.</span>
          <input className="input" type="password" required minLength={12} autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} />
        </label>
        <div className="form-actions">
          <button className="btn primary" disabled={reset.isPending}>Reset password</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
  )
}

function accessSummary(user: Account): string {
  if (!user.scoped) return 'All devices'
  const groups = user.access.filter(a => a.kind === 'group').length
  const devices = user.access.filter(a => a.kind === 'device').length
  const view = user.access.filter(a => a.view_only).length
  if (groups + devices === 0) return 'No devices'
  const parts = []
  if (groups) parts.push(`${groups} ${groups === 1 ? 'group' : 'groups'}`)
  if (devices) parts.push(`${devices} ${devices === 1 ? 'device' : 'devices'}`)
  return parts.join(', ') + (view ? (view === groups + devices ? ', view only' : `, ${view} view only`) : '')
}

function DeviceAccess({ user, onEdit }: { user: Account; onEdit: () => void }) {
  if (user.role === 'admin') return <span className="dim">All devices</span>
  return <button type="button" className="btn small access-button" aria-label={`Devices ${user.username} can reach: ${accessSummary(user)}. Change`} onClick={onEdit}>{accessSummary(user)}</button>
}

// AccessDialog chooses what a user can reach: everything, or some groups and devices, each in full
// (their role applies) or to view only.
function AccessDialog({ user, groups, devices, onClose, onSaved }: { user: Account | null; groups: DeviceGroup[]; devices: Device[]; onClose: () => void; onSaved: () => void }) {
  const ref = useRef<HTMLDialogElement>(null)
  // The dialog is keyed by user, so these start from the chosen user's access.
  const [scoped, setScoped] = useState(() => user?.scoped ?? false)
  const [entries, setEntries] = useState<AccessEntry[]>(() => user?.access ?? [])
  const [adding, setAdding] = useState('')
  const [find, setFind] = useState('')
  useEffect(() => {
    if (user) ref.current?.showModal()
    else ref.current?.close()
  }, [user])
  const save = useMutation({
    mutationFn: () => api.put(`/users/${user?.id}/scope`, { scoped, access: scoped ? entries : [] }),
    onSuccess: () => { onSaved(); onClose() },
  })
  const groupName = new Map(groups.map(g => [g.id, g.name]))
  const deviceLabel = new Map(devices.map(d => [d.id, deviceName(d)]))
  const taken = new Set(entries.map(e => e.id))
  const choices = [
    ...groups.filter(g => !taken.has(g.id)).map(g => ({ value: `group:${g.id}`, label: `Group: ${g.name}` })),
    ...devices.filter(d => !taken.has(d.id)).map(d => ({ value: `device:${d.id}`, label: `${deviceName(d)} (${d.host})` })),
  ].filter(c => !find || c.label.toLowerCase().includes(find.toLowerCase()))
  function add() {
    const [kind, id] = adding.split(':') as ['group' | 'device', string]
    if (!id) return
    setEntries([...entries, { kind, id, view_only: false }])
    setAdding('')
  }
  return (
    <dialog ref={ref} onCancel={onClose} className="access-dialog">
      <h2>What {user?.username} can reach</h2>
      <form className="form" onSubmit={e => { e.preventDefault(); save.mutate() }}>
        {save.isError && <div className="flash" role="alert">{save.error.message}</div>}
        <div className="segmented" role="group" aria-label="Which devices">
          <button type="button" aria-pressed={!scoped} onClick={() => setScoped(false)}>Every device</button>
          <button type="button" aria-pressed={scoped} onClick={() => setScoped(true)}>Only these</button>
        </div>
        {!scoped && <p className="dim">They see and work on every device, as their role allows.</p>}
        {scoped && (
          <>
            <p className="dim">Full use means their role applies to it. View only means they can look but not change, poll or acknowledge anything.</p>
            {entries.length === 0 && <p className="access-empty">Nothing yet, so they would see no devices.</p>}
            <ul className="access-list">
              {entries.map((e, i) => (
                <li key={e.id}>
                  <span className="access-name">{e.kind === 'group' ? <>Group <b>{groupName.get(e.id) ?? 'deleted group'}</b></> : <b>{deviceLabel.get(e.id) ?? 'deleted device'}</b>}</span>
                  <select className="input compact" aria-label={`Level for ${e.kind === 'group' ? groupName.get(e.id) : deviceLabel.get(e.id)}`} value={e.view_only ? 'view' : 'full'} onChange={ev => setEntries(entries.map((x, j) => (j === i ? { ...x, view_only: ev.target.value === 'view' } : x)))}>
                    <option value="full">Full use</option>
                    <option value="view">View only</option>
                  </select>
                  <button type="button" className="btn small" aria-label="Remove" onClick={() => setEntries(entries.filter((_, j) => j !== i))}>Remove</button>
                </li>
              ))}
            </ul>
            <div className="access-add">
              <input className="input compact" type="search" placeholder="Find a group or device" aria-label="Find a group or device" value={find} onChange={e => setFind(e.target.value)} />
              <select className="input compact" aria-label="Group or device to add" value={adding} onChange={e => setAdding(e.target.value)}>
                <option value="">Choose…</option>
                {choices.slice(0, 300).map(c => <option key={c.value} value={c.value}>{c.label}</option>)}
              </select>
              <button type="button" className="btn" disabled={!adding} onClick={add}>Add</button>
            </div>
          </>
        )}
        <div className="form-actions">
          <button className="btn primary" disabled={save.isPending}>Save access</button>
          <button type="button" className="btn" onClick={onClose}>Cancel</button>
        </div>
      </form>
    </dialog>
  )
}

export function Users({ me }: { me: User }) {
  usePageTitle('Users')
  const queryClient = useQueryClient()
  const users = useQuery({ queryKey: ['users'], queryFn: () => api.get<Account[]>('/users') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
  const devices = useQuery({ queryKey: ['devices'], queryFn: () => api.get<Device[]>('/devices') })
  const [accessFor, setAccessFor] = useState<Account | null>(null)
  const customRoles = useQuery({ queryKey: ['roles'], queryFn: () => api.get<{ roles: CustomRole[] }>('/roles') })
  const [username, setUsername] = useState('')
  const [displayName, setDisplayName] = useState('')
  const [role, setRole] = useState<Account['role']>('operator')
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [listError, setListError] = useState('')
  const [resetting, setResetting] = useState<Account | null>(null)
  const [clearing, setClearing] = useState<Account | null>(null)
  const refresh = () => queryClient.invalidateQueries({ queryKey: ['users'] })

  const create = useMutation({
    mutationFn: () => api.post('/users', { username, display_name: displayName, role, password }),
    onSuccess: () => { setUsername(''); setDisplayName(''); setPassword(''); setError(''); refresh() },
    onError: e => setError(e.message),
  })
  const assign = useMutation({
    mutationFn: ({ user, roleId }: { user: Account; roleId: string }) => api.put(`/users/${user.id}/custom-role`, { role_id: roleId }),
    onSuccess: () => { setListError(''); refresh() },
    onError: e => { setListError(e.message); refresh() },
  })
  const update = useMutation({
    mutationFn: (u: Account) => api.patch(`/users/${u.id}`, { display_name: u.display_name, role: u.role, disabled: u.disabled }),
    onSuccess: () => { setListError(''); refresh() },
    onError: e => { setListError(e.message); refresh() },
  })
  const clear2fa = useMutation({
    mutationFn: (u: Account) => api.delete(`/users/${u.id}/2fa`),
    onSuccess: () => { setClearing(null); refresh() },
    onError: e => { setClearing(null); setListError(e.message) },
  })

  function submit(event: FormEvent) {
    event.preventDefault()
    setError('')
    create.mutate()
  }

  return (
    <>
      <div className="head"><h1>Users<span className="sub">Administrators manage everything. Operators manage devices. Viewers can only look.</span></h1></div>
      <div className="grid">
        <section className="card s12">
          {listError && <div className="flash" role="alert" style={{ marginBottom: 12 }}>{listError}</div>}
          {users.isPending && <p role="status" className="loading">Loading…</p>}
          {users.isError && <div className="notice" role="alert">{users.error.message}</div>}
          {users.data && (
            <div className="tbl">
              <table>
                <thead><tr><th>User</th><th>Role</th><th>Sees</th><th>Status</th><th>Two-factor</th><th className="num">Last sign-in</th><th /></tr></thead>
                <tbody>
                  {users.data.map(u => (
                    <tr key={u.id} className={u.disabled ? 'muted-row' : ''}>
                      <td className="nw"><strong>{u.username}</strong>{u.display_name && <span className="dim"> · {u.display_name}</span>}{u.id === me.id && <span className="dim"> (you)</span>}</td>
                      <td><RoleSelect label={`Role for ${u.username}`} custom={customRoles.data?.roles} value={u.custom_role_id ? `custom:${u.custom_role_id}` : u.role} onChange={next => next.startsWith('custom:') ? assign.mutate({ user: u, roleId: next.slice(7) }) : update.mutate({ ...u, role: next })} /></td>
                      <td><DeviceAccess user={u} onEdit={() => setAccessFor(u)} /></td>
                      <td>{u.disabled ? <Status kind="off">Disabled</Status> : u.must_change_password ? <Status kind="warning">Must change password</Status> : <Status kind="good">Active</Status>}</td>
                      <td>{u.two_factor_enabled ? <Status kind="good">On</Status> : <Status kind="off">Off</Status>}</td>
                      <td className="num nw">{ago(u.last_login_at)}</td>
                      <td className="table-actions">
                        <div className="actions">
                          <button className="btn small" onClick={() => setResetting(u)}>Reset password</button>
                          {u.two_factor_enabled && <button className="btn small" onClick={() => setClearing(u)}>Reset two-factor</button>}
                          <button className="btn small" onClick={() => update.mutate({ ...u, disabled: !u.disabled })}>{u.disabled ? 'Enable' : 'Disable'}</button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
        <Card className="s12" title="Add user">
          <form className="form" onSubmit={submit}>
            {error && <div className="flash" role="alert">{error}</div>}
            <div className="row even">
              <label className="field">Username<input className="input" required spellCheck={false} autoCapitalize="none" autoComplete="off" value={username} onChange={e => setUsername(e.target.value)} /></label>
              <label className="field">Display name<input className="input" autoComplete="off" value={displayName} onChange={e => setDisplayName(e.target.value)} /></label>
            </div>
            <div className="row even">
              <label className="field">Role<RoleSelect value={role} onChange={setRole} /></label>
              <label className="field">Temporary password <span className="hint">12 or more characters. They change it at first sign-in.</span><input className="input" type="password" required minLength={12} autoComplete="new-password" value={password} onChange={e => setPassword(e.target.value)} /></label>
            </div>
            <div className="form-actions"><button className="btn primary" disabled={create.isPending}>Add user</button></div>
          </form>
        </Card>
      </div>
      <AccessDialog key={accessFor?.id ?? 'none'} user={accessFor} groups={groups.data ?? []} devices={devices.data ?? []} onClose={() => setAccessFor(null)} onSaved={refresh} />
      <PasswordDialog user={resetting} onClose={() => setResetting(null)} onSaved={() => { setResetting(null); refresh() }} />
      <Confirm open={!!clearing} title={`Reset two-factor for ${clearing?.username}?`} body="They'll sign in with only a password until they set it up again. Use this if they've lost their authenticator and recovery codes." confirm="Reset two-factor" busy={clear2fa.isPending} onConfirm={() => clearing && clear2fa.mutate(clearing)} onCancel={() => setClearing(null)} />
    </>
  )
}
