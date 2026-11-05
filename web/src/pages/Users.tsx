import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { Card, Confirm, Status, usePageTitle } from '../components/ui'
import { api, type User } from '../lib/api'
import { ago } from '../lib/format'
import type { Account, CustomRole, DeviceGroup } from '../lib/types'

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

function DeviceAccess({ user, groups, onSaved }: { user: Account; groups: DeviceGroup[]; onSaved: () => void }) {
  const save = useMutation({
    mutationFn: (groupId: string) => api.put(`/users/${user.id}/scope`, groupId ? { scoped: true, groups: [groupId] } : { scoped: false, groups: [] }),
    onSettled: onSaved,
  })
  if (user.role === 'admin') return <span className="dim">All devices</span>
  return (
    <select className="input compact" aria-label={`Devices ${user.username} can see`} value={user.scoped ? user.groups[0] ?? '' : ''} disabled={save.isPending} onChange={e => save.mutate(e.target.value)}>
      <option value="">All devices</option>
      {groups.map(g => <option key={g.id} value={g.id}>{g.name}</option>)}
    </select>
  )
}

export function Users({ me }: { me: User }) {
  usePageTitle('Users')
  const queryClient = useQueryClient()
  const users = useQuery({ queryKey: ['users'], queryFn: () => api.get<Account[]>('/users') })
  const groups = useQuery({ queryKey: ['groups'], queryFn: () => api.get<DeviceGroup[]>('/groups') })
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
                      <td><DeviceAccess user={u} groups={groups.data ?? []} onSaved={refresh} /></td>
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
      <PasswordDialog user={resetting} onClose={() => setResetting(null)} onSaved={() => { setResetting(null); refresh() }} />
      <Confirm open={!!clearing} title={`Reset two-factor for ${clearing?.username}?`} body="They'll sign in with only a password until they set it up again. Use this if they've lost their authenticator and recovery codes." confirm="Reset two-factor" busy={clear2fa.isPending} onConfirm={() => clearing && clear2fa.mutate(clearing)} onCancel={() => setClearing(null)} />
    </>
  )
}
